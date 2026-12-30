package openaifrontier

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
)

func TestInfo_IsValid(t *testing.T) {
	info := New().Info()
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(info.Gaps, []string{"no-public-api"}) {
		t.Fatalf("gaps %v", info.Gaps)
	}
}

func TestDetect_NeverDetects(t *testing.T) {
	a, err := New().Detect(context.Background(), connectortest.FakeEnv{}.Env())
	if err != nil || a.Detected {
		t.Fatalf("Detect = %+v, %v", a, err)
	}
}

func TestSync_IsNotConnected(t *testing.T) {
	r := connector.Runner{Client: connectortest.Options(), Now: func() time.Time { return connectortest.Now }}
	results, err := r.Run(context.Background(), []connector.Job{{Connector: New()}})
	if err != nil {
		t.Fatal(err)
	}
	res := results[0]
	if res.Problem == nil || res.Problem.Code != connector.CodeNotConnected {
		t.Fatalf("problem %+v", res.Problem)
	}
	if !slices.Contains(res.Gaps, connector.Gap{Name: connector.GapNoPublicAPI, Reason: connector.CodeNotVisible}) {
		t.Fatalf("gaps %+v", res.Gaps)
	}
}
