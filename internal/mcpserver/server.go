package mcpserver

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"time"
)

// Options says what a server answers from.
type Options struct {
	// Find gives the path of the report, or ErrNoReport when there is none yet.
	// It is asked again for every question, so the report of a new run is used
	// without a restart.
	Find func() (string, error)
	// Own reports whether a report file is the user's own. Find can lead to a
	// file that somebody else put there. Nil takes any file: the user named it.
	Own func(info fs.FileInfo) bool
	// SourceNames are the display names of the sources, by id.
	SourceNames map[string]string
	// Version is the version of this program.
	Version string
	// Home is the user's home folder, shown as ~ in the path of the report.
	Home string
	// Now is the clock a report's age is told by. Nil is the real one.
	Now func() time.Time
	// Notes gets a line when something fails inside the server. Nil drops it.
	Notes io.Writer
}

// refusal is an error whose text is written for the person who asked.
type refusal string

func (r refusal) Error() string { return string(r) }

// ErrNoReport says that no run has made a report, and what makes one.
const ErrNoReport = refusal("There is no Trustabl Discover report of this user account yet. " +
	"Ask the person you work with to run trustabl-discover in a terminal: it makes a report, and the next question is answered from it. " +
	"This server only reads a finished report and never starts a scan.")

type server struct {
	Options
	last *report // the report that was read last
}

// Serve answers the messages of in on out, in the order they come, one line
// each. It returns when in ends, when ctx is done, or with an error when a
// stream fails.
func Serve(ctx context.Context, in io.Reader, out io.Writer, o Options) error {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Notes == nil {
		o.Notes = io.Discard
	}
	s := &server{Options: o}
	// The input is read on the side, because a read cannot be stopped: a
	// server that is told to stop would wait for one more line.
	lines := make(chan line)
	go readLines(ctx, in, lines)
	for {
		select {
		case <-ctx.Done():
			return nil
		case l, more := <-lines:
			if !more {
				return nil
			}
			if l.err != nil {
				return fmt.Errorf("could not read a message: %w", l.err)
			}
			answer := s.handle(ctx, l)
			if answer == nil {
				continue
			}
			if _, err := out.Write(append(answer, '\n')); err != nil {
				return fmt.Errorf("could not write an answer: %w", err)
			}
		}
	}
}

// handle gives the answer to one line, or nil when it wants none.
func (s *server) handle(ctx context.Context, l line) []byte {
	var (
		r      request
		result any
		e      *rpcError
	)
	if l.tooLong {
		e = invalidRequest("a message may be at most 256 KiB")
	} else if r, e = parse(l.text); e == nil {
		if r.id == nil {
			return nil
		}
		result, e = s.run(ctx, r)
	}
	answer, err := reply(r.id, result, e)
	if err != nil {
		fmt.Fprintf(s.Notes, "trustabl-discover: an answer could not be encoded: %v\n", err)
		answer, _ = reply(r.id, nil, &rpcError{Code: codeInternal, Message: "Internal error"})
	}
	return answer
}

// run answers one request. A fault inside the server ends that request alone.
func (s *server) run(ctx context.Context, r request) (result any, e *rpcError) {
	defer func() {
		if fault := recover(); fault != nil {
			fmt.Fprintf(s.Notes, "trustabl-discover: a request failed inside the server: %v\n", fault)
			result, e = nil, &rpcError{Code: codeInternal, Message: "Internal error"}
		}
	}()
	current, e := r.current()
	if e != nil {
		return nil, e
	}
	switch {
	case r.method == "server/discover":
		return s.discover(), nil
	case r.method == "initialize" && !current:
		return s.initialize(r)
	case r.method == "ping" && !current:
		return struct{}{}, nil
	case r.method == "tools/list":
		return s.listTools(r, current)
	case r.method == "tools/call":
		return s.callTool(ctx, r, current)
	}
	return nil, &rpcError{Code: codeNoMethod, Message: "Method not found"}
}
