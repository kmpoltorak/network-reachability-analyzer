package checker

import (
	"context"
	"errors"
	"net"
	"strconv"
	"syscall"
	"time"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
)

func Classify(err error) string {
	if err == nil {
		return "SUCCESS"
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return "DNS_ERROR"
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout() {
		return "TIMEOUT"
	}
	for _, v := range []struct {
		err   error
		class string
	}{
		{syscall.ECONNREFUSED, "CONNECTION_REFUSED"},
		{syscall.ENETUNREACH, "NETWORK_UNREACHABLE"},
		{syscall.EHOSTUNREACH, "HOST_UNREACHABLE"},
		{syscall.ECONNRESET, "CONNECTION_RESET"},
	} {
		if errors.Is(err, v.err) {
			return v.class
		}
	}
	return "OTHER_ERROR"
}

func Check(ctx context.Context, t model.Task) model.Result {
	start := time.Now().UTC()
	c, cancel := context.WithTimeout(ctx, time.Duration(t.TimeoutMS)*time.Millisecond)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(c, "tcp", net.JoinHostPort(t.Host, strconv.Itoa(t.Port)))
	end := time.Now().UTC()
	if conn != nil {
		conn.Close()
	}
	class := Classify(err)
	diagnostic := ""
	// Never persist resolver internals or arbitrary error strings.
	if err != nil {
		diagnostic = class
	}
	duration := float64(end.Sub(start)) / float64(time.Millisecond)
	return model.Result{
		TaskID: t.ID, EndpointID: t.EndpointID, AgentID: t.AgentID,
		LeaseToken: t.LeaseToken, ScheduledAt: t.ScheduledAt,
		StartedAt: start, CompletedAt: end, DurationMS: duration,
		LatencyMS: duration, Class: class, Diagnostic: diagnostic,
	}
}

// Run uses exactly workers goroutines and propagates cancellation to every dial.
func Run(ctx context.Context, tasks []model.Task, workers int) []model.Result {
	workers = max(1, min(workers, 512))
	jobs := make(chan model.Task)
	out := make(chan model.Result, workers)
	done := make(chan struct{})
	for range workers {
		go func() {
			defer func() { done <- struct{}{} }()
			for t := range jobs {
				out <- Check(ctx, t)
			}
		}()
	}
	go func() {
		defer close(jobs)
		for _, t := range tasks {
			select {
			case jobs <- t:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		for range workers {
			<-done
		}
		close(out)
	}()
	results := make([]model.Result, 0, len(tasks))
	for r := range out {
		results = append(results, r)
	}
	return results
}
