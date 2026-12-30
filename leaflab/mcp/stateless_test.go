package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
)

type roundRobinReplicaTransport struct {
	mu      sync.Mutex
	targets []*url.URL
	next    int
	token   string
	base    http.RoundTripper
}

func (rt *roundRobinReplicaTransport) setTarget(index int, rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.targets[index] = u
	return nil
}

func (rt *roundRobinReplicaTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rt.mu.Lock()
	target := rt.targets[rt.next%len(rt.targets)]
	rt.next++
	rt.mu.Unlock()

	clone := r.Clone(r.Context())
	clone.URL.Scheme = target.Scheme
	clone.URL.Host = target.Host
	clone.Host = target.Host
	if rt.token != "" {
		clone.Header.Set("Authorization", "Bearer "+rt.token)
	}
	return rt.base.RoundTrip(clone)
}

func newReplicaServer(t *testing.T, label string) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	from := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)

	client := &fakeLeafLabClient{
		regionResp: &leaflabapipb.GetRegionTreeResponse{
			Regions: []*leaflabapipb.RegionTreeNode{
				{RegionId: 1, Name: label, FullPath: label, OwnerDisplayName: "Alice"},
			},
		},
		sensorsResp: &leaflabapipb.ListSensorsResponse{
			Sensors: []*leaflabapipb.SensorSummary{
				{SensorId: 10, SensorName: "Temp", BoardId: 1, BoardName: "b1", SensorType: "temperature", Unit: "C"},
			},
		},
		queryResp: &leaflabapipb.QueryReadingsResponse{
			From:     timestamppb.New(from),
			To:       timestamppb.New(to),
			TimeZone: "UTC",
		},
	}
	verifier := &fakeTokenVerifier{
		caller: CallerIdentity{Identity: "user-stateless", Origin: apitoken.OriginSignIn},
	}

	handler, err := NewMCPHandler(Config{}, client, verifier)
	require.NoError(t, err)

	var count atomic.Int64
	counted := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		handler.ServeHTTP(w, r)
	})

	srv := httptest.NewServer(counted)
	return srv, &count
}

func TestNewMCPHandler_StatelessMultiReplicaAndRecreate(t *testing.T) {
	srvA, hitsA := newReplicaServer(t, "ReplicaA")
	defer srvA.Close()

	srvB, hitsB := newReplicaServer(t, "ReplicaB")

	urlA, err := url.Parse(srvA.URL)
	require.NoError(t, err)
	urlB, err := url.Parse(srvB.URL)
	require.NoError(t, err)

	rr := &roundRobinReplicaTransport{
		targets: []*url.URL{urlA, urlB},
		token:   "valid-signin-token",
		base:    http.DefaultTransport,
	}

	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "stateless-test-client", Version: "0.1.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   "http://leaflab-mcp.local/mcp",
		HTTPClient: &http.Client{Transport: rr},
	}, nil)
	require.NoError(t, err)
	defer session.Close()

	// Consecutive requests alternating between independent replicas A and B.
	listed, err := session.ListTools(ctx, &mcp.ListToolsParams{})
	require.NoError(t, err)
	assert.Len(t, listed.Tools, len(knownReadTools)+len(ConfigurationRPCs))

	for _, call := range []mcp.CallToolParams{
		{Name: "find_locations", Arguments: map[string]any{}},
		{Name: "find_sensors", Arguments: map[string]any{}},
		{Name: "reading_summary", Arguments: map[string]any{"from": "2026-05-01T00:00:00Z", "to": "2026-05-02T00:00:00Z"}},
		{Name: "reading_series", Arguments: map[string]any{"from": "2026-05-01T00:00:00Z", "to": "2026-05-02T00:00:00Z"}},
	} {
		res, err := session.CallTool(ctx, &call)
		require.NoError(t, err, "tool %s failed across replicas", call.Name)
		assert.False(t, res.IsError, "tool %s returned error result", call.Name)
	}

	assert.Greater(t, hitsA.Load(), int64(0), "expected replica A to handle requests")
	assert.Greater(t, hitsB.Load(), int64(0), "expected replica B to handle requests")

	// Tear down replica B and replace it with a brand-new handler instance.
	srvB.Close()
	srvB2, hitsB2 := newReplicaServer(t, "ReplicaB2")
	defer srvB2.Close()
	require.NoError(t, rr.setTarget(1, srvB2.URL))

	hitsABefore := hitsA.Load()
	listed, err = session.ListTools(ctx, &mcp.ListToolsParams{})
	require.NoError(t, err)
	assert.Len(t, listed.Tools, len(knownReadTools)+len(ConfigurationRPCs))

	for _, call := range []mcp.CallToolParams{
		{Name: "find_locations", Arguments: map[string]any{}},
		{Name: "find_sensors", Arguments: map[string]any{}},
		{Name: "reading_summary", Arguments: map[string]any{"from": "2026-05-01T00:00:00Z", "to": "2026-05-02T00:00:00Z"}},
	} {
		res, err := session.CallTool(ctx, &call)
		require.NoError(t, err, "tool %s failed after recreating replica B", call.Name)
		assert.False(t, res.IsError, "tool %s returned error result after recreate", call.Name)
	}

	assert.Greater(t, hitsA.Load(), hitsABefore, "expected replica A to keep handling requests")
	assert.Greater(t, hitsB2.Load(), int64(0), "expected recreated replica B2 to handle requests")
}
