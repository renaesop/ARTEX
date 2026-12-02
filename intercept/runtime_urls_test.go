package intercept

import (
	"context"
	"github.com/Autumn-27/artex/db"
	"testing"
)

func TestRuntimeCommandPreservesURLBlocksWithoutTargetExtraction(t *testing.T) {
	g := newGate(t)
	g.store.rules = []db.AssetInterceptRule{{Kind: "exact_url", Pattern: "https://example.test/private", Enabled: true}}
	ctx := WithTargetScope(context.Background(), g.scope)
	if res := GateRuntimeCommandURLs(ctx, "Bash", `curl https://example.test/private`); res.Code != TargetRuleBlocked {
		t.Fatalf("URL rule lost: %+v", res)
	}
	if res := GateRuntimeCommandURLs(ctx, "Bash", `curl -A Chrome/131.0.0.0 -d '$(curl http://127.0.0.1/)' https://unapproved.test/`); res.Code != "" {
		t.Fatalf("text created target approval: %+v", res)
	}
	if g.res.total() != 0 {
		t.Fatal("text targets were DNS resolved")
	}
}
