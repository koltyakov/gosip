package gosip

import (
	"bytes"
	"io"
	"net/http"
)

// maxReplayBytes caps request bodies of a known size which are buffered in memory for replays
const maxReplayBytes int64 = 10 << 20 // 10MB

// prepareRequestBody prepares a request body for replays before the first attempt:
//   - bodies with GetBody (e.g. created by http.NewRequest from bytes or strings) are rebuilt with GetBody;
//   - bodies of a size known to be within maxReplayBytes, and bodies which http.NewRequest
//     couldn't measure (ContentLength 0), are buffered and get GetBody;
//   - larger bodies and bodies of an explicitly unknown size (ContentLength -1) are streamed as is.
//
// A body with GetBody is rebuilt for every attempt after auth and hooks are applied (see attemptBody).
func prepareRequestBody(req *http.Request) error {
	if req.GetBody != nil || req.Body == nil || req.Body == http.NoBody {
		return nil
	}
	if req.ContentLength < 0 || req.ContentLength > maxReplayBytes {
		return nil // streamed
	}

	original := req.Body
	buf, err := io.ReadAll(original)
	_ = original.Close()
	if err != nil {
		return err
	}

	// ContentLength is left as is: a declared length which doesn't match the content
	// fails in the transport, a ContentLength 0 body is sent with chunked encoding
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(buf)), nil
	}
	req.Body, _ = req.GetBody()
	return nil
}

// attemptBody is the body of a request as it's sent by an attempt
type attemptBody struct {
	rebuild func() (io.ReadCloser, error) // GetBody the body is sent with
	stream  bool                          // a body which can't be replayed
}

// setAttemptBody sets the body to send after auth and hooks are applied.
// A request with GetBody before the first attempt (rebuild) gets its body rebuilt for every attempt,
// so a hook which reads the body (e.g. to log it) doesn't change what is sent. Otherwise the body
// is sent as left by auth and hooks, it's replayed with GetBody they provide, if any.
// A body without GetBody can't be replayed. A body sent with trailers isn't replayed either:
// the trailers map is shared by attempts, a transport might still send the trailers of a previous attempt.
func setAttemptBody(req *http.Request, rebuild func() (io.ReadCloser, error)) (attemptBody, error) {
	if rebuild != nil {
		rc, err := rebuild()
		if err != nil {
			return attemptBody{}, err
		}
		req.Body = rc
	} else {
		rebuild = req.GetBody
	}
	hasBody := req.Body != nil && req.Body != http.NoBody
	return attemptBody{
		rebuild: rebuild,
		stream:  hasBody && (rebuild == nil || len(req.Trailer) > 0),
	}, nil
}

// replayable checks whether the body can be sent again
func (b attemptBody) replayable() bool {
	return !b.stream
}

// next sets a fresh request body for the next attempt,
// before auth and hooks of the attempt are applied
func (b attemptBody) next(req *http.Request) error {
	if b.rebuild == nil || b.stream {
		return nil
	}
	rc, err := b.rebuild()
	if err != nil {
		return err
	}
	req.Body = rc
	return nil
}

// wireRequest copies a request for an attempt. The transport owns the copy, the request
// itself is changed for the next attempt (headers, body) while the transport might still use
// the copy. The trailers map is shared, not copied: trailers might be set while the body is sent.
func wireRequest(req *http.Request) *http.Request {
	trailer := req.Trailer
	req.Trailer = nil
	wire := req.Clone(req.Context())
	req.Trailer = trailer
	wire.Trailer = trailer
	return wire
}

// closeRequestBody closes the request body when a request ends before it's passed to the transport,
// as the transport would do (http.Client.Do closes the request body, even on errors)
func closeRequestBody(req *http.Request) {
	if req.Body != nil && req.Body != http.NoBody {
		_ = req.Body.Close()
	}
}
