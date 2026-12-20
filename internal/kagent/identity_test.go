package kagent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	apiv1 "github.com/kagent-dev/kagent/go/api/gen/kagent/api/v1"
)

type fakeIdentity struct {
	apiv1.AgentIdentityServiceClient
	auth []string
}

func (f *fakeIdentity) ResolveAgentIdentity(ctx context.Context, _ *apiv1.ResolveAgentIdentityRequest, _ ...grpc.CallOption) (*apiv1.ResolveAgentIdentityResponse, error) {
	md, _ := metadata.FromOutgoingContext(ctx)
	f.auth = append(f.auth, md.Get("authorization")...)
	return &apiv1.ResolveAgentIdentityResponse{Agent: &apiv1.AgentIdentity{Namespace: "agents", Name: "implementor"}, SessionId: "s1"}, nil
}

func actorJWT(aud []string) string {
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	return enc(map[string]string{"alg": "RS256"}) + "." + enc(map[string]any{"sub": "actor/agents/implementor", "aud": aud, "exp": time.Now().Add(time.Hour).Unix()}) + ".sig"
}

func TestOnlyTokensForOurAudienceAreResolvedWithTheTokenAlone(t *testing.T) {
	f := &fakeIdentity{}
	r := newResolver(&Client{cfg: Config{CallTimeout: time.Second}, now: time.Now}, "any-messages", f)
	if _, err := r.Resolve(context.Background(), actorJWT([]string{"kagent-agent-info", "other-mcp"})); !errors.Is(err, ErrUnknownAgent) {
		t.Fatalf("a token for another server: %v", err)
	}
	if len(f.auth) != 0 {
		t.Fatal("kagent was asked about a token that is not for us")
	}
	tok := actorJWT([]string{"kagent-agent-info", "any-messages"})
	id, err := r.Resolve(context.Background(), tok)
	if err != nil {
		t.Fatal(err)
	}
	if id.Namespace != "agents" || id.Name != "implementor" || id.Session != "s1" {
		t.Fatalf("identity = %+v", id)
	}
	if len(f.auth) != 1 || f.auth[0] != "Bearer "+tok {
		t.Fatalf("authorization = %v: the actor token must be the only credential", f.auth)
	}
}
