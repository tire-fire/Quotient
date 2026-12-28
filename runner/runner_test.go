package main

import (
	"context"
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dbaseqp/Quotient/engine"
	"github.com/dbaseqp/Quotient/engine/checks"
	"github.com/dbaseqp/Quotient/tests/testutil"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWaitForRetryWaitsDelay(t *testing.T) {
	start := time.Now()
	assert.True(t, waitForRetry(context.Background(), 50*time.Millisecond, start.Add(time.Second)))
	assert.GreaterOrEqual(t, time.Since(start), 50*time.Millisecond)
}

func TestWaitForRetrySkipsWhenDeadlineTooClose(t *testing.T) {
	start := time.Now()
	assert.False(t, waitForRetry(context.Background(), time.Second, start.Add(500*time.Millisecond)))
	assert.Less(t, time.Since(start), 100*time.Millisecond, "should not sleep when no retry fits")
}

func TestWaitForRetryStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.False(t, waitForRetry(ctx, time.Second, time.Now().Add(time.Minute)))
}

type stalledCheck struct{ checks.Service }

func (c *stalledCheck) Run(ctx context.Context, _ uint, _ string, _ uint) checks.Result {
	<-ctx.Done()
	return checks.Result{}
}

func (c *stalledCheck) Verify(string, string, int, int, int, int) error { return nil }

type attemptCheck struct {
	checks.Service
	run func(context.Context) checks.Result
}

func (c *attemptCheck) Run(ctx context.Context, _ uint, _ string, _ uint) checks.Result {
	return c.run(ctx)
}

func (c *attemptCheck) Verify(string, string, int, int, int, int) error { return nil }

func TestRunAttemptsWaitsForTimedOutCheckCleanupBeforeRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		canceled, allowCleanup, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
		calls := 0
		check := &attemptCheck{Service: checks.Service{Timeout: 1}}
		check.run = func(ctx context.Context) checks.Result {
			calls++
			if calls == 1 {
				<-ctx.Done()
				close(canceled)
				<-allowCleanup
				return checks.Result{Error: "check timeout exceeded"}
			}
			return checks.Result{Status: ctx.Err() == nil, Target: "retry.example.test"}
		}

		task := &engine.Task{Attempts: 2, Deadline: time.Now().Add(5 * time.Second)}
		result := checks.Result{Points: 7}
		go func() {
			defer close(finished)
			runAttempts(t.Context(), check, task, &result)
		}()

		<-canceled
		synctest.Wait()
		callsDuringCleanup := calls
		close(allowCleanup)
		<-finished

		require.Equal(t, 1, callsDuringCleanup, "the next attempt must wait for cleanup")
		require.Equal(t, 2, calls)
		require.True(t, result.Status)
		require.Empty(t, result.Error)
		require.Equal(t, "retry.example.test", result.Target)
		require.Equal(t, 7, result.Points)
	})
}

func TestRunAttemptsDoesNotStartExpiredTask(t *testing.T) {
	check := &attemptCheck{Service: checks.Service{Timeout: 10}}
	check.run = func(context.Context) checks.Result {
		t.Fatal("expired task started")
		return checks.Result{}
	}
	task := &engine.Task{Attempts: 2, Deadline: time.Now().Add(-time.Second)}
	result := checks.Result{Points: 7}
	runAttempts(t.Context(), check, task, &result)
	require.False(t, result.Status)
	require.Equal(t, "timeout", result.Error)
	require.Equal(t, 7, result.Points)
}

func TestRunAttemptsRoundDeadlineWinsOverCheckTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		check := &attemptCheck{Service: checks.Service{Timeout: 10}}
		check.run = func(ctx context.Context) checks.Result {
			calls++
			<-ctx.Done()
			return checks.Result{Status: true}
		}
		task := &engine.Task{Attempts: 2, Deadline: time.Now().Add(time.Second)}
		result := checks.Result{Points: 7}

		runAttempts(t.Context(), check, task, &result)

		require.Equal(t, 1, calls)
		require.False(t, result.Status)
		require.Equal(t, "timeout", result.Error)
		require.Equal(t, 7, result.Points)
	})
}

func TestHandleTaskKeepsPointsWhenRoundEndsFirst(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	rdb, _ := testutil.StartContainers(t)
	ctx := context.Background()
	require.NoError(t, rdb.Client.Del(ctx, "results").Err())

	task := &engine.Task{
		TeamID: 1, ServiceType: "Stalled", ServiceName: "box-stalled", RoundID: 1,
		Attempts: 1, Deadline: time.Now().Add(100 * time.Millisecond),
	}
	handleTask(ctx, rdb.Client, &stalledCheck{checks.Service{Points: 7, Timeout: 5}}, task)

	raw, err := rdb.Client.LPop(ctx, "results").Result()
	require.NoError(t, err)
	var result checks.Result
	require.NoError(t, json.Unmarshal([]byte(raw), &result))
	assert.False(t, result.Status)
	assert.Equal(t, "timeout", result.Error)
	assert.Equal(t, 7, result.Points, "a failed check still counts toward the service's possible points")
}
