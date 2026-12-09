package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/koltyakov/gosip"
)

//go:generate ggen -ent Folder -conf -mods Select,Expand -helpers Data,Normalized

// Folder represents SharePoint Lists & Document Libraries Folder API queryable object struct
// Always use NewFolder constructor instead of &Folder{}
type Folder struct {
	client    *gosip.SPClient
	config    *RequestConfig
	endpoint  string
	modifiers *ODataMods
}

// FolderInfo - folder API response payload structure
type FolderInfo struct {
	Exists            bool      `json:"Exists"`
	IsWOPIEnabled     bool      `json:"IsWOPIEnabled"`
	ItemCount         int       `json:"ItemCount"`
	Name              string    `json:"Name"`
	ProgID            string    `json:"ProgID"`
	ServerRelativeURL string    `json:"ServerRelativeUrl"`
	TimeCreated       time.Time `json:"TimeCreated"`
	TimeLastModified  time.Time `json:"TimeLastModified"`
	UniqueID          string    `json:"UniqueId"`
	WelcomePage       string    `json:"WelcomePage"`
}

// FolderResp - folder response type with helper processor methods
type FolderResp []byte

// NewFolder ...
func NewFolder(client *gosip.SPClient, endpoint string, config *RequestConfig) *Folder {
	return &Folder{
		client:    client,
		endpoint:  endpoint,
		config:    config,
		modifiers: NewODataMods(),
	}
}

// ToURL gets endpoint with modificators raw URL
func (folder *Folder) ToURL() string {
	return toURL(folder.endpoint, folder.modifiers)
}

// Get gets this folder data object
func (folder *Folder) Get() (FolderResp, error) {
	client := NewHTTPClient(folder.client)
	return client.Get(folder.ToURL(), folder.config)
}

// Update updates Folder's metadata with properties provided in `body` parameter
// where `body` is byte array representation of JSON string payload relevant to SP.Folder object
func (folder *Folder) Update(body []byte) (FolderResp, error) {
	body = patchMetadataType(body, "SP.Folder")
	client := NewHTTPClient(folder.client)
	return client.Update(folder.endpoint, bytes.NewBuffer(body), folder.config)
}

// Delete deletes this folder (can't be restored from a recycle bin)
func (folder *Folder) Delete() error {
	client := NewHTTPClient(folder.client)
	_, err := client.Delete(folder.endpoint, folder.config)
	return err
}

// Recycle moves this folder to the recycle bin
func (folder *Folder) Recycle() error {
	client := NewHTTPClient(folder.client)
	endpoint := fmt.Sprintf("%s/Recycle", folder.endpoint)
	_, err := client.Post(endpoint, nil, folder.config)
	return err
}

// Folders gets sub folders queryable collection
func (folder *Folder) Folders() *Folders {
	return NewFolders(
		folder.client,
		fmt.Sprintf("%s/Folders", folder.endpoint),
		folder.config,
	)
}

// ParentFolder gets parent folder of this folder
func (folder *Folder) ParentFolder() *Folder {
	return NewFolder(
		folder.client,
		fmt.Sprintf("%s/ParentFolder", folder.endpoint),
		folder.config,
	)
}

// Props gets Properties API instance queryable collection for this Folder
func (folder *Folder) Props() *Properties {
	return NewProperties(
		folder.client,
		fmt.Sprintf("%s/Properties", folder.endpoint),
		folder.config,
		"folder",
	)
}

// Files gets files queryable collection in this folder
func (folder *Folder) Files() *Files {
	return NewFiles(
		folder.client,
		fmt.Sprintf("%s/Files", folder.endpoint),
		folder.config,
	)
}

// ListItemAllFields gets this folder Item data object metadata
func (folder *Folder) ListItemAllFields() (ListItemAllFieldsResp, error) {
	endpoint := fmt.Sprintf("%s/ListItemAllFields", folder.endpoint)
	apiURL, _ := url.Parse(endpoint)

	query := apiURL.Query()
	for k, v := range folder.modifiers.Get() {
		query.Set(k, TrimMultiline(v))
	}

	apiURL.RawQuery = query.Encode()
	client := NewHTTPClient(folder.client)

	data, err := client.Get(apiURL.String(), folder.config)
	if err != nil {
		return nil, err
	}
	data = NormalizeODataItem(data)
	return data, nil
}

// GetItem gets this folder Item API object metadata
func (folder *Folder) GetItem() (*Item, error) {
	// A scoped copy with verbose mode forced, the caller's context and custom headers are kept
	scoped := NewFolder(folder.client, folder.endpoint, readConfig(folder.config))
	data, err := scoped.Select("Id").ListItemAllFields()
	if err != nil {
		return nil, err
	}

	res := &struct {
		Metadata struct {
			URI string `json:"uri"`
		} `json:"__metadata"`
	}{}

	err = json.Unmarshal(data, &res)
	if err != nil {
		return nil, err
	}
	if res.Metadata.URI == "" {
		return nil, fmt.Errorf("can't get item URI from the response")
	}

	item := NewItem(
		folder.client,
		res.Metadata.URI,
		folder.config,
	)
	return item, nil
}

// ContextInfo gets current Context Info object data
func (folder *Folder) ContextInfo() (*ContextInfo, error) {
	return NewContext(folder.client, folder.ToURL(), folder.config).Get()
}

// ToDo:
// StorageMetrics

// ensureFolder ensures folder existence by its server relative URL
// mode: modern (SP 2016 and newer), legacy (SP 2013)
func ensureFolder(web *Web, serverRelativeURL string, currentRelativeURL string, mode string) ([]byte, error) {
	// A copy of the web's config, the context and custom headers are kept
	conf := patchConfigHeaders(web.config, map[string]string{
		"X-Gosip-NoRetry": "true",
		"X-Gosip-NoHooks": "true",
	})

	getFolder := web.GetFolderByPath
	if mode == "legacy" {
		getFolder = web.GetFolder
	}

	data, err := getFolder(currentRelativeURL).Conf(conf).Get()
	if err != nil {
		splitted := strings.Split(currentRelativeURL, "/")
		if len(splitted) == 1 {
			return nil, err
		}
		splitted = splitted[0 : len(splitted)-1]
		currentRelativeURL = strings.Join(splitted, "/")
		return ensureFolder(web, serverRelativeURL, currentRelativeURL, mode)
	}

	curFolders := strings.Split(currentRelativeURL, "/")
	expFolders := strings.Split(serverRelativeURL, "/")

	if len(curFolders) == len(expFolders) {
		return data, nil
	}

	createFolders := expFolders[len(curFolders):]
	for _, folder := range createFolders {
		name := folder
		if mode == "modern" {
			// Quote the decoded name before escaping the new path segment.
			name = strings.ReplaceAll(name, "'", "''")
		}
		data, err = getFolder(currentRelativeURL).Folders().Add(url.PathEscape(name))
		if err != nil {
			return nil, err
		}
		currentRelativeURL += "/" + folder
	}

	return data, nil
}
