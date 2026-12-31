package connector

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestInteractionLog_Line(t *testing.T) {
	l := &InteractionLog{}
	l.record("GET", "/api/v1/apps", false, 200, "", 500*time.Millisecond, false)
	l.record("GET", "/api/v1/apps", false, 429, "E0000047", 500*time.Millisecond, false)
	l.record("GET", "/api/v1/apps", false, 200, "", 500*time.Millisecond, true)
	l.record("POST", "/token", true, 200, "", 1234567*time.Microsecond, false)
	var b bytes.Buffer
	n, err := l.WriteTo(&b)
	want := "GET /api/v1/apps requests=3 retries=1 status=200:2,429:1 codes=E0000047:1 duration=1.5s\n" +
		"POST /token requests=1 retries=0 status=200:1 duration=1.235s\n"
	if err != nil || b.String() != want || n != int64(len(want)) {
		t.Fatalf("got %q (%d, %v)", b.String(), n, err)
	}
}

func TestInteractionLog_EndpointsAreCopies(t *testing.T) {
	l := &InteractionLog{}
	l.record("GET", "/b", false, 200, "", 0, false)
	l.record("GET", "/a", false, 200, "", 0, false)
	eps := l.Endpoints()
	if eps[0].Template != "/b" || eps[1].Template != "/a" {
		t.Fatalf("order %+v", eps)
	}
	eps[0].Statuses[200] = 99
	eps[0].Requests = 99
	if again := l.Endpoints(); again[0].Statuses[200] != 1 || again[0].Requests != 1 {
		t.Fatal("Endpoints handed out the log's own data")
	}
}

func TestInteractionLog_UntemplatedPathIsRedacted(t *testing.T) {
	srv, _ := scripted(step{200, nil, "{}"})
	defer srv.Close()
	c, _ := retryClient(ClientOptions{})
	_, err := c.Do(t.Context(), func() (*Request, error) {
		return &Request{URL: srv.URL + "/api/v1/users/00u1abc/grants"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Interactions().Endpoints()[0].Template; got != "/{}/{}/{}/{}/{}" {
		t.Fatalf("template %q", got)
	}
}

func TestInteractionLog_HoldsOnlyItsFields(t *testing.T) {
	typ := reflect.TypeOf(EndpointStats{})
	var names []string
	for i := 0; i < typ.NumField(); i++ {
		names = append(names, typ.Field(i).Name)
	}
	want := "Method,Template,Requests,Retries,Statuses,Codes,SignIn,Duration"
	if strings.Join(names, ",") != want {
		t.Fatalf("fields %v", names)
	}
}

func TestInteractionLog_ConcurrentUse(t *testing.T) {
	l := &InteractionLog{}
	done := make(chan struct{})
	for i := 0; i < 8; i++ {
		go func() {
			for j := 0; j < 100; j++ {
				l.record("GET", "/a", false, 200, "", time.Millisecond, j > 0)
				_ = l.Endpoints()
			}
			done <- struct{}{}
		}()
	}
	for i := 0; i < 8; i++ {
		<-done
	}
	if e := l.Endpoints()[0]; e.Requests != 800 || e.Retries != 792 {
		t.Fatalf("%+v", e)
	}
}
