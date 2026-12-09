package spmock

import (
	"strconv"
	"strings"
	"time"
)

/*
Chunked file upload sessions: File/StartUpload(uploadId), ContinueUpload(uploadId,fileOffset),
FinishUpload(uploadId,fileOffset) and CancelUpload(uploadId).

Chunks are staged in a session; the file content changes on FinishUpload only.
The offsets returned by StartUpload/ContinueUpload are Edm.Int64 (strings in JSON).
*/

type uploadSession struct {
	id      string
	file    *file
	user    int
	data    []byte
	started time.Time
}

func (m *model) uploadSessions() map[string]*uploadSession {
	res, ok := m.ext["uploadSessions"].(map[string]*uploadSession)
	if !ok {
		res = map[string]*uploadSession{}
		m.ext["uploadSessions"] = res
	}
	return res
}

func uploadID(s segment) (string, error) {
	id := strings.ToLower(strings.Trim(s.str("uploadid", 0), "{}"))
	if !isGUID(id) {
		return "", errBadRequest("The uploadId parameter must be a valid GUID.")
	}
	return id, nil
}

// uploadSessionFor resolves an active session of a file and checks the offset
func (c *ctx) uploadSessionFor(f *file, s segment, checkOffset bool) (*uploadSession, error) {
	id, err := uploadID(s)
	if err != nil {
		return nil, err
	}
	us, ok := c.m.uploadSessions()[id]
	if !ok || us.file != f {
		return nil, errNotFound("The upload session with id '" + id + "' doesn't exist or has expired.")
	}
	if checkOffset {
		offset, err := strconv.ParseInt(s.str("fileoffset", 1), 10, 64)
		if err != nil || offset != int64(len(us.data)) {
			return nil, errBadRequest("The provided fileOffset " + s.str("fileoffset", 1) + " doesn't match the current upload offset " + strconv.Itoa(len(us.data)) + ".")
		}
	}
	return us, nil
}

func offsetValue(method string, n int) *value {
	return &value{name: method, typ: "Edm.Int64", v: strconv.Itoa(n)}
}

func init() {
	onMethod("file", "startupload", func(c *ctx, f *file, s segment) (any, error) {
		id, err := uploadID(s)
		if err != nil {
			return nil, err
		}
		if f.checkOutType == 0 && f.checkedOutBy != c.user.id {
			return nil, errForbidden("The file " + f.serverRelativeURL() + " is checked out for editing by another user.")
		}
		sessions := c.m.uploadSessions()
		if _, exists := sessions[id]; exists {
			return nil, errConflict("An upload session with id '" + id + "' already exists.")
		}
		for _, us := range sessions {
			if us.file == f {
				return nil, &spError{status: 423, code: "-2147018894, Microsoft.SharePoint.SPFileLockException",
					msg: "The file \"" + f.serverRelativeURL() + "\" is locked for shared use by " + c.user.title + "."}
			}
		}
		us := &uploadSession{id: id, file: f, user: c.user.id, data: append([]byte(nil), c.body...), started: time.Now().UTC()}
		sessions[id] = us
		return offsetValue("StartUpload", len(us.data)), nil
	})
	onMethod("file", "continueupload", func(c *ctx, f *file, s segment) (any, error) {
		us, err := c.uploadSessionFor(f, s, true)
		if err != nil {
			return nil, err
		}
		us.data = append(us.data, c.body...)
		return offsetValue("ContinueUpload", len(us.data)), nil
	})
	onMethod("file", "finishupload", func(c *ctx, f *file, s segment) (any, error) {
		us, err := c.uploadSessionFor(f, s, true)
		if err != nil {
			return nil, err
		}
		delete(c.m.uploadSessions(), us.id)
		f.content = append(us.data, c.body...)
		f.modified = time.Now().UTC()
		f.minorVersion++
		if f.item != nil {
			f.item.version++
			f.item.modified = f.modified
			f.item.editorID = c.user.id
			c.m.logChange(2, "File", f.item.list, f.item)
		}
		return f, nil
	})
	onMethod("file", "cancelupload", func(c *ctx, f *file, s segment) (any, error) {
		us, err := c.uploadSessionFor(f, s, false)
		if err != nil {
			return nil, err
		}
		delete(c.m.uploadSessions(), us.id)
		return voidResult(c, "CancelUpload"), nil
	})
}
