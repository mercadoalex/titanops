package ebeecontrol

import (
	"context"
	"errors"
	"testing"
	"time"
)

func notImplPlan() (ResponsePlan, ThreatAssessment) {
	plan := ResponsePlan{
		PodID:     "pod-1",
		Namespace: "default",
		Actions: []PlannedAction{
			{ActionType: ActionPodIsolation, Target: "pod-1", Priority: 1},
			{ActionType: ActionIPBlock, Target: "pod-1", Priority: 2},
		},
	}
	return plan, ThreatAssessment{Classification: "critical"}
}

func fastRetryConfig() ResponseConfig {
	return ResponseConfig{
		IsolationMaxRetries:    3,
		IsolationRetryInterval: time.Millisecond,
		IPBlockMaxRetries:      3,
		IPBlockRetryInterval:   time.Millisecond,
	}
}

func TestStubIsolationAndBlockReturnNotImplemented(t *testing.T) {
	if err := isolatePodNotImplemented(context.Background(), "pod-1"); !errors.Is(err, ErrNotImplemented) {
		t.Errorf("isolatePodNotImplemented = %v, want ErrNotImplemented", err)
	}
	if err := blockIPNotImplemented(context.Background(), "pod-1"); !errors.Is(err, ErrNotImplemented) {
		t.Errorf("blockIPNotImplemented = %v, want ErrNotImplemented", err)
	}
}

func TestNotImplementedIsolationIsAFailureNotASuccess(t *testing.T) {
	plan, assessment := notImplPlan()
	var isolateCalls, blockCalls int
	var alerts []string
	deps := ResponseExecutorDeps{
		IsolatePod: func(ctx context.Context, podID string) error {
			isolateCalls++
			return isolatePodNotImplemented(ctx, podID)
		},
		BlockIP: func(ctx context.Context, podID string) error {
			blockCalls++
			return blockIPNotImplemented(ctx, podID)
		},
		DeployHoneytokens: func(context.Context, string, int) error { return nil },
		SendAlert: func(_ context.Context, msg string) error {
			alerts = append(alerts, msg)
			return nil
		},
	}

	res := ExecuteResponse(context.Background(), plan, assessment, fastRetryConfig(), deps)

	if res.AllSucceeded {
		t.Fatal("a plan whose actions are not implemented must not report success")
	}
	for _, a := range res.Actions {
		if a.Result != ActionFailure {
			t.Errorf("action %s result = %v, want failure", a.ActionType, a.Result)
		}
		if a.RetryCount != 0 {
			t.Errorf("action %s retried %d times; a not-implemented action must not be retried", a.ActionType, a.RetryCount)
		}
	}
	if isolateCalls != 1 || blockCalls != 1 {
		t.Errorf("expected exactly one call each, got isolate=%d block=%d", isolateCalls, blockCalls)
	}
	if len(res.CriticalFailures) != 1 {
		t.Errorf("expected the isolation failure to be escalated, got %v", res.CriticalFailures)
	}
	if len(alerts) == 0 {
		t.Error("expected an alert for the failed isolation")
	}
}

func TestOrdinaryIsolationErrorsAreStillRetried(t *testing.T) {
	plan, assessment := notImplPlan()
	plan.Actions = plan.Actions[:1]
	calls := 0
	deps := ResponseExecutorDeps{
		IsolatePod: func(context.Context, string) error {
			calls++
			return errors.New("api timeout")
		},
		BlockIP:           func(context.Context, string) error { return nil },
		DeployHoneytokens: func(context.Context, string, int) error { return nil },
		SendAlert:         func(context.Context, string) error { return nil },
	}
	res := ExecuteResponse(context.Background(), plan, assessment, fastRetryConfig(), deps)
	if calls != 4 { // first attempt plus 3 retries
		t.Errorf("expected 4 attempts for an ordinary error, got %d", calls)
	}
	if res.AllSucceeded {
		t.Error("exhausted retries must be a failure")
	}
}
