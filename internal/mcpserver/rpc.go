package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

// maxRequest is the longest message the server takes, with its line end. No
// question it knows comes near it, and a longer one is never held in memory.
const maxRequest = 256 << 10

// The errors of JSON-RPC, and the one the protocol adds that this server uses.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeNoMethod       = -32601
	codeInvalidParams  = -32602
	codeInternal       = -32603
	codeVersion        = -32022
)

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func invalidRequest(why string) *rpcError {
	return &rpcError{Code: codeInvalidRequest, Message: "Invalid Request: " + why}
}

func invalidParams(why string) *rpcError {
	return &rpcError{Code: codeInvalidParams, Message: why}
}

// object is a JSON object with its names as they were sent. A Go struct would
// take a name in any case.
type object = map[string]json.RawMessage

// request is a message that wants an answer.
type request struct {
	id     json.RawMessage // as it was sent
	method string
	params object
}

// line is one line of the input.
type line struct {
	text    []byte
	tooLong bool  // the line was over maxRequest, and text is empty
	err     error // the input could not be read to its end
}

// readLines sends each line of in that holds something, then closes lines. The
// rest of a line over maxRequest is dropped as it is read.
func readLines(ctx context.Context, in io.Reader, lines chan<- line) {
	defer close(lines)
	send := func(l line) bool {
		select {
		case lines <- l:
			return true
		case <-ctx.Done():
			return false
		}
	}
	r := bufio.NewReaderSize(in, maxRequest)
	tooLong := false
	for {
		part, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			tooLong = true
			continue
		}
		l := line{tooLong: tooLong}
		if !tooLong {
			l.text = bytes.Clone(bytes.Trim(part, " \t\r\n"))
		}
		tooLong = false
		if (l.tooLong || len(l.text) > 0) && !send(l) {
			return
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				send(line{err: err})
			}
			return
		}
	}
}

// parse reads one message. A message that wants no answer, which is a
// notification or an answer to a request this server never sent, gives a
// request with no id and no error. With an error the id is there when it could
// be read.
func parse(text []byte) (request, *rpcError) {
	if !utf8.Valid(text) || !json.Valid(text) {
		return request{}, &rpcError{Code: codeParse, Message: "Parse error: Invalid JSON"}
	}
	msg, ok := objectOf(text)
	if !ok {
		return request{}, invalidRequest("a message is one JSON object")
	}
	var r request
	id, asks := msg["id"]
	if asks {
		if c := id[0]; c != '"' && c != '-' && (c < '0' || c > '9') {
			return r, invalidRequest("id must be a string or a number")
		}
		r.id = id
	}
	if v, _ := stringOf(msg["jsonrpc"]); v != "2.0" {
		return r, invalidRequest(`jsonrpc must be "2.0"`)
	}
	method, given := msg["method"]
	if !given {
		_, result := msg["result"]
		_, failure := msg["error"]
		if result || failure {
			return request{}, nil
		}
		return r, invalidRequest("method is missing")
	}
	if r.method, ok = stringOf(method); !ok {
		return r, invalidRequest("method must be a string")
	}
	if !asks {
		return request{}, nil
	}
	if params, given := msg["params"]; given && string(params) != "null" {
		if r.params, ok = objectOf(params); !ok {
			return r, invalidParams("Invalid params: they must be an object")
		}
	}
	return r, nil
}

// reply is the answer to the request with this id. An id that could not be read
// is left out: the protocol allows no null there.
func reply(id json.RawMessage, result any, e *rpcError) ([]byte, error) {
	return json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id,omitempty"`
		Result  any             `json:"result,omitempty"`
		Error   *rpcError       `json:"error,omitempty"`
	}{"2.0", id, result, e})
}

// objectOf reads a JSON object. It gives false for anything else.
func objectOf(raw json.RawMessage) (object, bool) {
	var o object
	err := json.Unmarshal(raw, &o)
	return o, err == nil && o != nil
}

// stringOf reads a JSON string. It gives false for anything else.
func stringOf(raw json.RawMessage) (string, bool) {
	var s *string
	if json.Unmarshal(raw, &s) != nil || s == nil {
		return "", false
	}
	return *s, true
}
