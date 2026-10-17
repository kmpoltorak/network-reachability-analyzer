package checker

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

func TestTCPAndBoundedPool(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	host, rawPort, _ := net.SplitHostPort(listener.Addr().String())
	port, _ := strconv.Atoi(rawPort)
	tasks := make([]model.Task, 40)
	for i := range tasks {
		tasks[i] = model.Task{ID: fmt.Sprint(i), Host: host, Port: port, TimeoutMS: 500}
	}
	results := Run(context.Background(), tasks, 3)
	if len(results) != len(tasks) {
		t.Fatalf("got %d results", len(results))
	}
	for _, result := range results {
		if result.Class != "SUCCESS" || result.DurationMS < 0 {
			t.Fatalf("unexpected result: %+v", result)
		}
	}
	listener.Close()
	if got := Check(context.Background(), tasks[0]).Class; got != "CONNECTION_REFUSED" {
		t.Fatalf("closed listener: %s", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	Run(ctx, tasks, 2)
	if time.Since(start) > time.Second {
		t.Fatal("canceled pool did not stop")
	}
}

func TestClassifyWrappedErrors(t *testing.T) {
	tests := []struct {
		err  error
		want string
	}{
		{nil, "SUCCESS"},
		{&net.DNSError{Err: "not found", IsNotFound: true}, "DNS_ERROR"},
		{context.DeadlineExceeded, "TIMEOUT"},
		{syscall.ECONNREFUSED, "CONNECTION_REFUSED"},
		{syscall.ENETUNREACH, "NETWORK_UNREACHABLE"},
		{syscall.EHOSTUNREACH, "HOST_UNREACHABLE"},
		{syscall.ECONNRESET, "CONNECTION_RESET"},
		{syscall.EIO, "OTHER_ERROR"},
	}
	for _, tt := range tests {
		err := tt.err
		if err != nil {
			err = fmt.Errorf("dial: %w", err)
		}
		if got := Classify(err); got != tt.want {
			t.Fatalf("%v: got %s; want %s", err, got, tt.want)
		}
	}
}
