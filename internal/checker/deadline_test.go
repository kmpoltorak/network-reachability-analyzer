package checker

import (
	"context"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

func TestTCPDeadlineInIsolatedNetwork(t *testing.T) {
	address := os.Getenv("NRA_TEST_TIMEOUT_ADDRESS")
	if address == "" {
		t.Skip("CI supplies a dropped TCP target inside a private Linux network namespace")
	}
	host, rawPort, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	result := Check(context.Background(), model.Task{Host: host, Port: port, TimeoutMS: 60})
	if result.Class != "TIMEOUT" {
		t.Fatalf("dropped SYN should time out: %+v", result)
	}
	if time.Since(started) > 2*time.Second {
		t.Fatal("TCP deadline was not enforced")
	}
}
