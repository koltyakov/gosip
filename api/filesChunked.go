package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/google/uuid"
)

// AddChunkedOptions provides optional settings for AddChunked method
type AddChunkedOptions struct {
	Overwrite bool                                    // should overwrite existing file
	Progress  func(data *FileUploadProgressData) bool // on progress callback, execute custom logic on each chunk, if the Progress is used it should return "true" to continue upload otherwise upload is canceled
	ChunkSize int                                     // chunk size in bytes
}

// FileUploadProgressData describes Progress callback options
type FileUploadProgressData struct {
	UploadID    string
	Stage       string
	ChunkSize   int
	BlockNumber int
	FileOffset  int
}

// AddChunked uploads a file in chunks (streaming), is a good fit for large files. Supported starting from SharePoint 2016.
func (files *Files) AddChunked(name string, stream io.Reader, options *AddChunkedOptions) (FileResp, error) {
	// The file is resolved in the web of the files collection
	web := NewWeb(files.client, getWebEndpoint(files.client, files.endpoint), files.config)
	var file *File
	uploadID := uuid.New().String()

	cancelUpload := func() error {
		if file != nil {
			if err := file.cancelUpload(uploadID); err != nil {
				return err
			}
		}
		return fmt.Errorf("file upload was canceled")
	}

	// Default props, applied to a local copy not to modify the caller's options
	opts := AddChunkedOptions{
		Overwrite: true,
		ChunkSize: 10485760,
	}
	if options != nil {
		opts = *options
	}
	if opts.Progress == nil {
		opts.Progress = func(data *FileUploadProgressData) bool {
			return true
		}
	}
	if opts.ChunkSize <= 0 {
		opts.ChunkSize = 10485760
	}

	progress := &FileUploadProgressData{
		UploadID:    uploadID,
		Stage:       "starting",
		ChunkSize:   opts.ChunkSize,
		BlockNumber: 0,
		FileOffset:  0,
	}

	slot := make([]byte, opts.ChunkSize)
	var size int
	var readErr error
	for readErr == nil {
		// ReadFull conflates a short final chunk with a truncated source and
		// drops an error returned alongside the last bytes of a full chunk.
		for size < len(slot) && readErr == nil {
			var n int
			n, readErr = stream.Read(slot[size:])
			size += n
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			if file != nil {
				readErr = errors.Join(readErr, file.cancelUpload(uploadID))
			}
			return nil, fmt.Errorf("unable to read file stream: %w", readErr)
		}
		if size < len(slot) {
			break
		}

		// Initial chunked upload
		if file == nil {
			progress.Stage = "starting"
			if !opts.Progress(progress) {
				return nil, cancelUpload()
			}
			fileResp, err := files.Add(name, nil, opts.Overwrite)
			if err != nil {
				return nil, err
			}
			serverRelativeURL := fileResp.Data().ServerRelativeURL
			if serverRelativeURL == "" {
				return nil, fmt.Errorf("can't get file object")
			}
			file = web.GetFile(serverRelativeURL)
			offset, err := file.startUpload(uploadID, slot)
			if err != nil {
				return nil, err
			}
			progress.FileOffset = offset
		} else { // or continue chunk upload
			progress.Stage = "continue"
			if !opts.Progress(progress) {
				return nil, cancelUpload()
			}
			offset, err := file.continueUpload(uploadID, progress.FileOffset, slot)
			if err != nil {
				return nil, err
			}
			progress.FileOffset = offset
		}

		progress.BlockNumber++
		size = 0
	}

	if file == nil && size > 0 {
		// A non-empty file smaller than one chunk uses the ordinary upload API.
		return files.Add(name, slot[:size], opts.Overwrite)
	}

	progress.Stage = "finishing"
	if !opts.Progress(progress) {
		return nil, cancelUpload()
	}
	if file == nil {
		return files.Add(name, nil, opts.Overwrite)
	}
	return file.finishUpload(uploadID, progress.FileOffset, slot[:size])
}

// startUpload starts uploading a document using chunk API
func (file *File) startUpload(uploadID string, chunk []byte) (int, error) {
	client := NewHTTPClient(file.client)
	endpoint := fmt.Sprintf("%s/StartUpload(uploadId=guid'%s')", file.endpoint, uploadID)
	data, err := client.Post(endpoint, bytes.NewBuffer(chunk), file.config)
	if err != nil {
		return 0, err
	}
	data = NormalizeODataItem(data)
	if res, err := strconv.Atoi(string(data)); err == nil {
		return res, nil
	}
	res := &struct {
		StartUpload int `json:"StartUpload,string"` // With OData=verbose
		Value       int `json:"value,string"`       // With OData=minimanmetadata or nometadata
	}{}
	if err := json.Unmarshal(data, &res); err != nil {
		return 0, err
	}
	offset := res.StartUpload
	if offset == 0 {
		offset = res.Value
	}
	return offset, nil
}

// continueUpload continues uploading a document using chunk API
func (file *File) continueUpload(uploadID string, fileOffset int, chunk []byte) (int, error) {
	client := NewHTTPClient(file.client)
	endpoint := fmt.Sprintf("%s/ContinueUpload(uploadId=guid'%s',fileOffset=%d)", file.endpoint, uploadID, fileOffset)
	data, err := client.Post(endpoint, bytes.NewBuffer(chunk), file.config)
	if err != nil {
		return 0, err
	}
	data = NormalizeODataItem(data)
	if res, err := strconv.Atoi(string(data)); err == nil {
		return res, nil
	}
	res := &struct {
		ContinueUpload int `json:"ContinueUpload,string"` // With OData=verbose
		Value          int `json:"value,string"`          // With OData=minimanmetadata or nometadata
	}{}
	if err := json.Unmarshal(data, &res); err != nil {
		return 0, err
	}
	offset := res.ContinueUpload
	if offset == 0 {
		offset = res.Value
	}
	return offset, nil
}

// cancelUpload cancels document upload using chunk API
func (file *File) cancelUpload(uploadID string) error {
	client := NewHTTPClient(file.client)
	endpoint := fmt.Sprintf("%s/CancelUpload(uploadId=guid'%s')", file.endpoint, uploadID)
	_, err := client.Post(endpoint, nil, file.config)
	return err
}

// finishUpload finishes uploading a document using chunk API
func (file *File) finishUpload(uploadID string, fileOffset int, chunk []byte) (FileResp, error) {
	client := NewHTTPClient(file.client)
	endpoint := fmt.Sprintf("%s/FinishUpload(uploadId=guid'%s',fileOffset=%d)", file.endpoint, uploadID, fileOffset)
	return client.Post(endpoint, bytes.NewBuffer(chunk), file.config)
}
