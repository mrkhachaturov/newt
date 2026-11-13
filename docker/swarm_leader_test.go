package docker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"
)

func TestIsLeaderNode(t *testing.T) {
	cases := []struct {
		name string
		node swarm.Node
		want bool
	}{
		{"worker has no manager status", swarm.Node{}, false},
		{"reachable manager", swarm.Node{ManagerStatus: &swarm.ManagerStatus{Reachability: swarm.ReachabilityReachable}}, false},
		{"leader", swarm.Node{ManagerStatus: &swarm.ManagerStatus{Leader: true, Reachability: swarm.ReachabilityReachable}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isLeaderNode(tc.node); got != tc.want {
				t.Errorf("isLeaderNode() = %v, want %v", got, tc.want)
			}
		})
	}
}

// fakeDaemon answers /info and /nodes/{id} the way a swarm node would.
func fakeDaemon(t *testing.T, info, node string, nodeStatus int) *client.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Api-Version", "1.52")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/info"):
			_, _ = w.Write([]byte(info))
		case strings.Contains(r.URL.Path, "/nodes/"):
			w.WriteHeader(nodeStatus)
			_, _ = w.Write([]byte(node))
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	cli, err := client.New(client.WithHost("tcp://"+strings.TrimPrefix(srv.URL, "http://")), client.WithAPIVersion("1.52"))
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	return cli
}

const managerInfo = `{"Swarm":{"NodeID":"n1","LocalNodeState":"active","ControlAvailable":true}}`

func TestIsSwarmLeader(t *testing.T) {
	cases := []struct {
		name       string
		info       string
		node       string
		nodeStatus int
		want       bool
	}{
		{"leader manager", managerInfo, `{"ID":"n1","ManagerStatus":{"Leader":true,"Reachability":"reachable"}}`, 200, true},
		{"follower manager", managerInfo, `{"ID":"n1","ManagerStatus":{"Reachability":"reachable"}}`, 200, false},
		{"worker", `{"Swarm":{"NodeID":"n1","LocalNodeState":"active","ControlAvailable":false}}`, "", 200, false},
		{"standalone docker", `{"Swarm":{"LocalNodeState":"inactive"}}`, "", 200, false},
		{"node inspect fails", managerInfo, `{"message":"no leader"}`, 503, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cli := fakeDaemon(t, tc.info, tc.node, tc.nodeStatus)
			if got := isSwarmLeader(context.Background(), cli); got != tc.want {
				t.Errorf("isSwarmLeader() = %v, want %v", got, tc.want)
			}
		})
	}
}
