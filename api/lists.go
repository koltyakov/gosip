package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"

	"github.com/koltyakov/gosip"
)

//go:generate ggen -ent Lists -item List -conf -coll -mods Select,Expand,Filter,Top,OrderBy -helpers Data,Normalized

// Lists represent SharePoint Lists API queryable collection struct
// Always use NewLists constructor instead of &Lists{}
type Lists struct {
	client    *gosip.SPClient
	config    *RequestConfig
	endpoint  string
	modifiers *ODataMods
}

// ListsResp - lists response type with helper processor methods
type ListsResp []byte

// NewLists - Lists struct constructor function
func NewLists(client *gosip.SPClient, endpoint string, config *RequestConfig) *Lists {
	return &Lists{
		client:    client,
		endpoint:  endpoint,
		config:    config,
		modifiers: NewODataMods(),
	}
}

// ToURL gets endpoint with modificators raw URL
func (lists *Lists) ToURL() string {
	return toURL(lists.endpoint, lists.modifiers)
}

// Get gets Lists API queryable collection
func (lists *Lists) Get() (ListsResp, error) {
	client := NewHTTPClient(lists.client)
	return client.Get(lists.ToURL(), lists.config)
}

// GetByTitle gets a list by its Display Name (Title)
func (lists *Lists) GetByTitle(listTitle string) *List {
	list := NewList(
		lists.client,
		fmt.Sprintf("%s/GetByTitle('%s')", lists.endpoint, odataPathStr(listTitle)),
		lists.config,
	)
	return list
}

// GetByID gets a list by its ID (GUID)
func (lists *Lists) GetByID(listGUID string) *List {
	list := NewList(
		lists.client,
		fmt.Sprintf("%s('%s')", lists.endpoint, odataPathStr(listGUID)),
		lists.config,
	)
	return list
}

// Add creates new list on this web with a provided `title`.
// Along with title additional metadata can be provided in optional `metadata` string map object.
// `metadata` props should correspond to `SP.List` API type. Some props have defaults as BaseTemplate (100), AllowContentTypes (false), etc.
func (lists *Lists) Add(title string, metadata map[string]any) (ListResp, error) {
	// A copy, the caller's metadata map must not be modified
	metadata = maps.Clone(metadata)
	if metadata == nil {
		metadata = make(map[string]any)
	}

	metadata["__metadata"] = map[string]string{"type": "SP.List"}

	metadata["Title"] = title

	// Default values
	if metadata["BaseTemplate"] == nil {
		metadata["BaseTemplate"] = 100
	}
	if metadata["AllowContentTypes"] == nil {
		metadata["AllowContentTypes"] = false
	}
	if metadata["ContentTypesEnabled"] == nil {
		metadata["ContentTypesEnabled"] = false
	}

	parameters, _ := json.Marshal(metadata)
	body := string(parameters)

	client := NewHTTPClient(lists.client)
	headers := getConfHeaders(lists.config)

	headers["Accept"] = "application/json;odata=verbose"
	headers["Content-Type"] = "application/json;odata=verbose;charset=utf-8"

	return client.Post(lists.endpoint, bytes.NewBuffer([]byte(body)), patchConfigHeaders(lists.config, headers))
}

// AddWithURI creates new list on this web with a provided `title` and `uri`.
// `url` stands for a system friendly URI (e.g. `custom-list`) while `title` is a human friendly name (e.g. `Custom List`).
// Along with uri and title additional metadata can be provided in optional `metadata` string map object.
// `metadata` props should correspond to `SP.List` API type. Some props have defaults as BaseTemplate (100), AllowContentTypes (false), etc.
func (lists *Lists) AddWithURI(title string, uri string, metadata map[string]any) ([]byte, error) {
	// A scoped copy, the caller's config must not be modified
	scoped := NewLists(lists.client, lists.endpoint, patchConfigHeaders(lists.config, HeadersPresets.Verbose.Headers))
	data, err := scoped.Add(uri, metadata)
	if err != nil {
		return nil, err
	}

	metadata = make(map[string]any)
	metadata["__metadata"] = map[string]string{"type": "SP.List"}
	metadata["Title"] = title
	body, _ := json.Marshal(metadata)

	listID := data.Data().ID
	if listID == "" {
		return nil, fmt.Errorf("can't get created list ID")
	}

	return lists.GetByID(listID).Update(body)
}
