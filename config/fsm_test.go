package config

import (
	"context"
	"sync"
	"testing"
	"time"

	_ "embed"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	fsm "github.com/tsarna/vinculum-fsm"
	"github.com/tsarna/vinculum/types"
	"github.com/zclconf/go-cty/cty"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

//go:embed testdata/fsm_basic.vcl
var fsmBasicTest []byte

//go:embed testdata/fsm_ctx_reactive.vcl
var fsmCtxReactiveTest []byte

func TestFsm_BasicConfig(t *testing.T) {
	logger, err := zap.NewDevelopment()
	require.NoError(t, err)

	config, diags := NewConfig().WithSources(fsmBasicTest).WithLogger(logger).Build()
	if diags.HasErrors() {
		t.Fatal(diags)
	}

	// FSM should be registered in the eval context.
	assert.Contains(t, config.Constants, "fsm")
	assert.Contains(t, config.CtyFsmMap, "door")

	// Extract the instance.
	capsule := config.CtyFsmMap["door"]
	inst, err := fsm.GetInstanceFromCapsule(capsule)
	require.NoError(t, err)

	assert.Equal(t, "door", inst.Name())

	// Start the FSM.
	for _, s := range config.Startables {
		require.NoError(t, s.Start())
	}
	defer func() {
		for i := len(config.Stoppables) - 1; i >= 0; i-- {
			config.Stoppables[i].Stop()
		}
	}()

	// Verify initial state.
	state, err := inst.State(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "closed", state)

	// Verify initial storage.
	val, err := inst.Get(context.Background(), []cty.Value{cty.StringVal("open_count")})
	require.NoError(t, err)
	assert.Equal(t, "0", val.AsBigFloat().String())

	val, err = inst.Get(context.Background(), []cty.Value{cty.StringVal("last_user")})
	require.NoError(t, err)
	assert.Equal(t, "unknown", val.AsString())
}

func TestFsm_SendEvent(t *testing.T) {
	logger, err := zap.NewDevelopment()
	require.NoError(t, err)

	config, diags := NewConfig().WithSources(fsmBasicTest).WithLogger(logger).Build()
	if diags.HasErrors() {
		t.Fatal(diags)
	}

	capsule := config.CtyFsmMap["door"]
	inst, err := fsm.GetInstanceFromCapsule(capsule)
	require.NoError(t, err)

	for _, s := range config.Startables {
		require.NoError(t, s.Start())
	}
	defer func() {
		for i := len(config.Stoppables) - 1; i >= 0; i-- {
			config.Stoppables[i].Stop()
		}
	}()

	// Send events via OnEvent (simulating send() or subscription).
	err = inst.OnEvent(context.Background(), "open", nil, nil)
	require.NoError(t, err)

	// Stop to drain queue.
	for i := len(config.Stoppables) - 1; i >= 0; i-- {
		config.Stoppables[i].Stop()
	}

	state, err := inst.State(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "open", state)
}

func TestFsm_WildcardTransition(t *testing.T) {
	logger, err := zap.NewDevelopment()
	require.NoError(t, err)

	config, diags := NewConfig().WithSources(fsmBasicTest).WithLogger(logger).Build()
	if diags.HasErrors() {
		t.Fatal(diags)
	}

	capsule := config.CtyFsmMap["door"]
	inst, err := fsm.GetInstanceFromCapsule(capsule)
	require.NoError(t, err)

	for _, s := range config.Startables {
		require.NoError(t, s.Start())
	}

	// Lock the door first.
	inst.OnEvent(context.Background(), "lock", nil, nil)
	// Emergency from locked -> closed (wildcard).
	inst.OnEvent(context.Background(), "emergency", nil, nil)

	for i := len(config.Stoppables) - 1; i >= 0; i-- {
		config.Stoppables[i].Stop()
	}

	state, err := inst.State(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "closed", state)
}

func TestFsm_GetSubscriberFromCapsule(t *testing.T) {
	logger, err := zap.NewDevelopment()
	require.NoError(t, err)

	config, diags := NewConfig().WithSources(fsmBasicTest).WithLogger(logger).Build()
	if diags.HasErrors() {
		t.Fatal(diags)
	}

	capsule := config.CtyFsmMap["door"]
	sub, err := GetSubscriberFromCapsule(capsule)
	require.NoError(t, err)
	assert.NotNil(t, sub)
}

//go:embed testdata/fsm_disabled.vcl
var fsmDisabledTest []byte

func TestFsm_Disabled(t *testing.T) {
	logger, err := zap.NewDevelopment()
	require.NoError(t, err)

	config, diags := NewConfig().WithSources(fsmDisabledTest).WithLogger(logger).Build()
	if diags.HasErrors() {
		t.Fatal(diags)
	}

	assert.NotContains(t, config.CtyFsmMap, "door")
}

//go:embed testdata/fsm_reactive.vcl
var fsmReactiveTest []byte

func TestFsm_ReactiveWhen(t *testing.T) {
	logger, err := zap.NewDevelopment()
	require.NoError(t, err)

	cfg, diags := NewConfig().WithSources(fsmReactiveTest).WithLogger(logger).Build()
	if diags.HasErrors() {
		t.Fatal(diags)
	}

	fsmCapsule := cfg.CtyFsmMap["hvac"]
	inst, err := fsm.GetInstanceFromCapsule(fsmCapsule)
	require.NoError(t, err)

	tempCapsule := cfg.CtyVarMap["temperature"]

	// Start everything.
	for _, s := range cfg.Startables {
		require.NoError(t, s.Start())
	}

	// Initially temperature=50, so "overheat" (>100) is false, state stays "idle".
	state, _ := inst.State(context.Background())
	assert.Equal(t, "idle", state)

	// Set temperature to 110 -- triggers overheat (false→true edge).
	setTemp := func(val int) {
		v := tempCapsule.EncapsulatedValue()
		s, ok := v.(interface {
			Set(context.Context, []cty.Value) (cty.Value, error)
		})
		require.True(t, ok, "temperature variable must be Settable")
		_, err := s.Set(context.Background(), []cty.Value{cty.NumberIntVal(int64(val))})
		require.NoError(t, err)
	}

	setTemp(110)

	// Stop to drain event queue and ensure transition completes.
	for i := len(cfg.Stoppables) - 1; i >= 0; i-- {
		cfg.Stoppables[i].Stop()
	}

	state, _ = inst.State(context.Background())
	assert.Equal(t, "cooling", state)
}

func TestFsm_ReactiveEdgeTrigger(t *testing.T) {
	logger, err := zap.NewDevelopment()
	require.NoError(t, err)

	cfg, diags := NewConfig().WithSources(fsmReactiveTest).WithLogger(logger).Build()
	if diags.HasErrors() {
		t.Fatal(diags)
	}

	fsmCapsule := cfg.CtyFsmMap["hvac"]
	inst, err := fsm.GetInstanceFromCapsule(fsmCapsule)
	require.NoError(t, err)

	tempCapsule := cfg.CtyVarMap["temperature"]
	setTemp := func(val int) {
		v := tempCapsule.EncapsulatedValue()
		s := v.(interface {
			Set(context.Context, []cty.Value) (cty.Value, error)
		})
		s.Set(context.Background(), []cty.Value{cty.NumberIntVal(int64(val))})
	}

	for _, s := range cfg.Startables {
		require.NoError(t, s.Start())
	}

	// Set temperature above 100 -- triggers overheat.
	setTemp(110)

	// Set temperature to 120 -- still above 100, should NOT re-fire (edge-triggered).
	setTemp(120)

	// The FSM should have transitioned only once (idle→cooling).
	// If it fired again, the self-transition would still leave it in cooling,
	// but the transition count would be 2. Let's check count.
	for i := len(cfg.Stoppables) - 1; i >= 0; i-- {
		cfg.Stoppables[i].Stop()
	}

	state, _ := inst.State(context.Background())
	assert.Equal(t, "cooling", state)

	count, _ := inst.Count(context.Background())
	assert.Equal(t, int64(1), count, "edge-triggered: should fire only once")
}

//go:embed testdata/fsm_hooks.vcl
var fsmHooksTest []byte

func TestFsm_Hooks(t *testing.T) {
	logger, err := zap.NewDevelopment()
	require.NoError(t, err)

	cfg, diags := NewConfig().WithSources(fsmHooksTest).WithLogger(logger).Build()
	if diags.HasErrors() {
		t.Fatal(diags)
	}

	fsmCapsule := cfg.CtyFsmMap["door"]
	inst, err := fsm.GetInstanceFromCapsule(fsmCapsule)
	require.NoError(t, err)

	logCapsule := cfg.CtyVarMap["log"]
	getLog := func() string {
		g := logCapsule.EncapsulatedValue().(interface {
			Get(context.Context, []cty.Value) (cty.Value, error)
		})
		v, _ := g.Get(context.Background(), nil)
		if v.IsNull() {
			return ""
		}
		return v.AsString()
	}

	// Start.
	for _, s := range cfg.Startables {
		require.NoError(t, s.Start())
	}

	// on_init should have fired.
	assert.Equal(t, "init", getLog())

	// Send "open" event: exit:closed -> action:open -> on_entry(increment) -> on_change
	inst.OnEvent(context.Background(), "open", nil, nil)

	// Send an unknown event while in "open" state to trigger on_event.
	inst.OnEvent(context.Background(), "unknown", nil, nil)

	// Stop to drain.
	for i := len(cfg.Stoppables) - 1; i >= 0; i-- {
		cfg.Stoppables[i].Stop()
	}

	// After the sequence, var.log should be "on_event:open" (the last set).
	assert.Equal(t, "on_event:open", getLog())

	// open_count should be 1.
	val, err := inst.Get(context.Background(), []cty.Value{cty.StringVal("open_count")})
	require.NoError(t, err)
	assert.Equal(t, "1", val.AsBigFloat().String())

	state, _ := inst.State(context.Background())
	assert.Equal(t, "open", state)
}

func TestFsm_GuardExpression(t *testing.T) {
	logger, err := zap.NewDevelopment()
	require.NoError(t, err)

	cfg, diags := NewConfig().WithSources(fsmHooksTest).WithLogger(logger).Build()
	if diags.HasErrors() {
		t.Fatal(diags)
	}

	fsmCapsule := cfg.CtyFsmMap["door"]
	inst, err := fsm.GetInstanceFromCapsule(fsmCapsule)
	require.NoError(t, err)

	for _, s := range cfg.Startables {
		require.NoError(t, s.Start())
	}

	// Guard on "lock" checks state(fsm.door) == "closed", which is true initially.
	inst.OnEvent(context.Background(), "lock", nil, nil)

	for i := len(cfg.Stoppables) - 1; i >= 0; i-- {
		cfg.Stoppables[i].Stop()
	}

	state, _ := inst.State(context.Background())
	assert.Equal(t, "locked", state)
}

func TestFsm_SnapshotRestore(t *testing.T) {
	logger, err := zap.NewDevelopment()
	require.NoError(t, err)

	cfg, diags := NewConfig().WithSources(fsmBasicTest).WithLogger(logger).Build()
	if diags.HasErrors() {
		t.Fatal(diags)
	}

	fsmCapsule := cfg.CtyFsmMap["door"]
	inst, err := fsm.GetInstanceFromCapsule(fsmCapsule)
	require.NoError(t, err)

	for _, s := range cfg.Startables {
		require.NoError(t, s.Start())
	}

	// Transition to "open" and set some storage.
	inst.OnEvent(context.Background(), "open", nil, nil)

	// Take a snapshot (via Get with no args).
	// Stop first to ensure the transition is processed.
	for i := len(cfg.Stoppables) - 1; i >= 0; i-- {
		cfg.Stoppables[i].Stop()
	}

	snap, err := inst.Get(context.Background(), nil)
	require.NoError(t, err)
	assert.Equal(t, "fsm", snap.GetAttr("_type").AsString())
	assert.Equal(t, "open", snap.GetAttr("state").AsString())

	// Create a fresh config and restore the snapshot.
	cfg2, diags := NewConfig().WithSources(fsmBasicTest).WithLogger(logger).Build()
	if diags.HasErrors() {
		t.Fatal(diags)
	}

	inst2, err := fsm.GetInstanceFromCapsule(cfg2.CtyFsmMap["door"])
	require.NoError(t, err)

	for _, s := range cfg2.Startables {
		require.NoError(t, s.Start())
	}

	// Restore the snapshot.
	_, err = inst2.Set(context.Background(), []cty.Value{snap})
	require.NoError(t, err)

	// Stop to drain queue (restore is async).
	for i := len(cfg2.Stoppables) - 1; i >= 0; i-- {
		cfg2.Stoppables[i].Stop()
	}

	state, _ := inst2.State(context.Background())
	assert.Equal(t, "open", state)
}

// varFromFsmCtxConfig pulls a *types.Variable from the config eval context.
func varFromFsmCtxConfig(t *testing.T, c *Config, name string) *types.Variable {
	t.Helper()
	varMap := c.EvalCtx().Variables["var"]
	capsule := varMap.GetAttr(name)
	v, err := types.GetVariableFromCapsule(capsule)
	require.NoError(t, err)
	return v
}

// TestFSM_ReactiveEventPreservesCtx verifies that the ctx a caller passes to
// a watched value's Set() flows through ReactiveExpr → EnqueueEvent → FSM
// event loop → hook evaluation — specifically, that the hook sees the
// caller's trace span in ctx.trace_id. Before the fix, reactive events lost
// the ctx entirely (context.Background() was used throughout).
func TestFSM_ReactiveEventPreservesCtx(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		_ = tp.Shutdown(context.Background())
		otel.SetTracerProvider(prev)
	})

	logger, err := zap.NewDevelopment()
	require.NoError(t, err)
	c, diags := NewConfig().WithSources(fsmCtxReactiveTest).WithLogger(logger).Build()
	require.False(t, diags.HasErrors(), "unexpected diagnostics: %v", diags)

	// The FSM's SetTracerProvider is only invoked automatically when an
	// OTLP client is configured in VCL. For this unit test we set it
	// directly on the instance so linked-root span behavior can be
	// observed via the in-memory exporter.
	inst, err := fsm.GetInstanceFromCapsule(c.CtyFsmMap["hvac"])
	require.NoError(t, err)
	inst.SetTracerProvider(tp)

	for _, s := range c.Startables {
		require.NoError(t, s.Start())
	}
	t.Cleanup(func() {
		for i := len(c.Stoppables) - 1; i >= 0; i-- {
			_ = c.Stoppables[i].Stop()
		}
	})

	temp := varFromFsmCtxConfig(t, c, "temp")
	captured := varFromFsmCtxConfig(t, c, "captured_trace")
	done := varFromFsmCtxConfig(t, c, "captured_done")

	// Start a parent span and use its ctx to drive the reactive trigger.
	parentTracer := tp.Tracer("test/fsm_parent")
	ctx, parentSpan := parentTracer.Start(context.Background(), "parent-op")
	parentTraceID := parentSpan.SpanContext().TraceID().String()

	_, err = temp.Set(ctx, []cty.Value{cty.NumberIntVal(150)})
	require.NoError(t, err)
	parentSpan.End()

	// FSM processing is async; wait for the hook to write the done flag.
	require.Eventually(t, func() bool {
		v, _ := done.Get(context.Background(), nil)
		return v.True()
	}, time.Second, 5*time.Millisecond, "on_entry hook should have fired")

	got, err := captured.Get(context.Background(), nil)
	require.NoError(t, err)
	require.Equal(t, cty.String, got.Type())
	gotTrace := got.AsString()

	// With a tracer configured on the FSM, every transition creates a
	// linked-root span. Inside the hook, ctx.trace_id is the FSM
	// transition's trace_id (a new root), NOT the parent's. This proves:
	//   1. ctx flowed across the queue boundary (trace_id non-empty),
	//   2. the FSM layer correctly spawns a new root (trace_id != parent).
	assert.NotEmpty(t, gotTrace, "hook's ctx.trace_id should be non-empty")
	assert.NotEqual(t, parentTraceID, gotTrace,
		"FSM transition is a linked root; trace_id should differ from parent")

	// Verify the FSM transition span in the exporter has a Link back to
	// the parent span — the OTel async-messaging correlation. The done flag
	// is written from inside the on_entry hook, but the transition span is
	// only ended (and thus exported) once the whole hook sequence returns,
	// so poll rather than reading the exporter once.
	var fsmSpan sdktrace.ReadOnlySpan
	require.Eventually(t, func() bool {
		for _, s := range exporter.GetSpans().Snapshots() {
			if s.Name() == "fsm.hvac/overheat" {
				fsmSpan = s
				return true
			}
		}
		return false
	}, time.Second, 5*time.Millisecond, "expected 'fsm.hvac/overheat' span in exporter")
	assert.Equal(t, gotTrace, fsmSpan.SpanContext().TraceID().String(),
		"hook ran under the FSM transition span")
	require.Len(t, fsmSpan.Links(), 1, "FSM span should have exactly one link")
	assert.Equal(t, parentTraceID, fsmSpan.Links()[0].SpanContext.TraceID().String(),
		"FSM span link should point at the caller's trace")
}

// TestFSM_CallerCancellationDoesNotInterruptHook verifies that if the caller
// cancels its ctx after enqueuing an event (but before the FSM event loop
// has dequeued it), the hook still runs. This is the cancellation-severance
// half of the fix.
func TestFSM_CallerCancellationDoesNotInterruptHook(t *testing.T) {
	logger, err := zap.NewDevelopment()
	require.NoError(t, err)
	c, diags := NewConfig().WithSources(fsmCtxReactiveTest).WithLogger(logger).Build()
	require.False(t, diags.HasErrors(), "unexpected diagnostics: %v", diags)

	for _, s := range c.Startables {
		require.NoError(t, s.Start())
	}
	t.Cleanup(func() {
		for i := len(c.Stoppables) - 1; i >= 0; i-- {
			_ = c.Stoppables[i].Stop()
		}
	})

	temp := varFromFsmCtxConfig(t, c, "temp")
	done := varFromFsmCtxConfig(t, c, "captured_done")

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel before Set so the reactive callback's ctx is already dead

	_, err = temp.Set(ctx, []cty.Value{cty.NumberIntVal(150)})
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		v, _ := done.Get(context.Background(), nil)
		return v.True()
	}, time.Second, 5*time.Millisecond,
		"hook should have run despite caller ctx cancellation")
}

// A hook sending itself more than its queue has room for cannot wait for the
// room, because the machine it would wait on is the one running the hook. The
// send that does not fit fails into on_error, and the transition completes.
func TestFsm_HookSendingToItsOwnFullQueueFails(t *testing.T) {
	src := []byte(`
var "error" {
    value = ""
}

fsm "burst" {
    initial    = "idle"
    queue_size = 2

    state "idle" {}
    state "done" {}

    event "go" {
        transition "idle" "done" {
            action = [
                send(ctx, fsm.burst, "noop", 1),
                send(ctx, fsm.burst, "noop", 2),
                send(ctx, fsm.burst, "noop", 3),
            ]
        }
    }

    on_error = set(var.error, ctx.error)
}
`)
	cfg, diags := NewConfig().WithSources(src).WithLogger(zap.NewNop()).Build()
	require.False(t, diags.HasErrors(), diags.Error())

	inst, err := fsm.GetInstanceFromCapsule(cfg.CtyFsmMap["burst"])
	require.NoError(t, err)
	errVar := varFromFsmCtxConfig(t, cfg, "error")

	for _, s := range cfg.Startables {
		require.NoError(t, s.Start())
	}
	t.Cleanup(func() {
		for i := len(cfg.Stoppables) - 1; i >= 0; i-- {
			cfg.Stoppables[i].Stop()
		}
	})

	require.NoError(t, inst.OnEvent(context.Background(), "go", nil, nil))

	require.Eventually(t, func() bool {
		state, _ := inst.State(context.Background())
		return state == "done"
	}, 2*time.Second, 5*time.Millisecond,
		"the transition never completed: its action is waiting for room only the machine can make")
	require.Eventually(t, func() bool { return inst.QueueDepth() == 0 },
		2*time.Second, 5*time.Millisecond, "the sends that fit were never finished")

	v, err := errVar.Get(context.Background(), nil)
	require.NoError(t, err)
	assert.Contains(t, v.AsString(), "mailbox is full")
}

// Nothing handles an on_error that fails itself, so it is logged — along with
// the error it was called for, which on_error was the thing reporting. The
// on_error failure is rendered against its source line, which is what the
// evaluation returning its diagnostics rather than their text buys.
func TestFsm_FailingOnErrorIsLoggedWithItsSource(t *testing.T) {
	src := []byte(`
fsm "m" {
    initial = "idle"

    state "idle" {}
    state "done" {}

    event "go" {
        transition "idle" "done" {
            action = tonumber(ctx.event)
        }
    }

    on_error = tonumber(ctx.hook)
}
`)
	cfg, diags := NewConfig().WithSources(src).WithLogger(zap.NewNop()).Build()
	require.False(t, diags.HasErrors(), diags.Error())

	core, logs := observer.New(zap.ErrorLevel)
	cfg.UserLogger = zap.New(core)

	inst, err := fsm.GetInstanceFromCapsule(cfg.CtyFsmMap["m"])
	require.NoError(t, err)
	for _, s := range cfg.Startables {
		require.NoError(t, s.Start())
	}
	t.Cleanup(func() {
		for i := len(cfg.Stoppables) - 1; i >= 0; i-- {
			cfg.Stoppables[i].Stop()
		}
	})

	// The action fails (the event name is not a number), and on_error fails in
	// turn (neither is the hook name).
	require.NoError(t, inst.OnEvent(context.Background(), "go", nil, nil))

	require.Eventually(t, func() bool {
		return logs.FilterMessage("FSM on_error hook failed").Len() > 0
	}, 2*time.Second, 5*time.Millisecond, "a failing on_error was discarded without a word")

	entry := logs.FilterMessage("FSM on_error hook failed").All()[0]
	fields := entry.ContextMap()
	assert.Equal(t, "m", fields["fsm"])
	assert.Equal(t, "action", fields["hook"], "the hook whose failure on_error was called for")
	assert.Contains(t, fields["error"], "on_error = tonumber(ctx.hook)",
		"the on_error failure should be rendered against its own source line")
	assert.Contains(t, fields["handling"], `cannot convert "go" to number`,
		"the error on_error was called for goes down with it")
}

// An event refused because the machine's queue is full did not consume its
// edge. If it did, the event could never fire again for as long as the
// expression stayed true — a refusal would silently become a permanent one.
//
// The nudge below is a second watchable, so the expression is re-evaluated
// while still true. Setting the first one back to false would clear the edge by
// itself and prove nothing.
func TestFsm_ReactiveEventRefusedForRoomKeepsItsEdge(t *testing.T) {
	src := []byte(`
var "go" {
    value = false
}

var "nudge" {
    value = false
}

fsm "m" {
    initial    = "idle"
    queue_size = 1

    state "idle" {}
    state "fired" {}

    event "start" {
        transition "idle" "idle" {
            action = [
                send(ctx, fsm.m, "noop", 1),
                set(ctx, var.go, true),
            ]
        }
    }

    event "fire" {
        when = get(var.go) || get(var.nudge)

        transition "idle" "fired" {}
    }
}
`)
	cfg, diags := NewConfig().WithSources(src).WithLogger(zap.NewNop()).Build()
	require.False(t, diags.HasErrors(), diags.Error())

	core, logs := observer.New(zap.WarnLevel)
	cfg.UserLogger = zap.New(core)

	inst, err := fsm.GetInstanceFromCapsule(cfg.CtyFsmMap["m"])
	require.NoError(t, err)
	nudge := varFromFsmCtxConfig(t, cfg, "nudge")

	for _, s := range cfg.Startables {
		require.NoError(t, s.Start())
	}
	t.Cleanup(func() {
		for i := len(cfg.Stoppables) - 1; i >= 0; i-- {
			cfg.Stoppables[i].Stop()
		}
	})

	// The action fills the one queue slot, then makes the `when` true: the
	// event it fires has nowhere to go, and cannot wait for room.
	require.NoError(t, inst.OnEvent(context.Background(), "start", nil, nil))

	require.Eventually(t, func() bool {
		return logs.FilterMessageSnippet("queue is full").Len() > 0
	}, 2*time.Second, 5*time.Millisecond, "the refused reactive event was never logged")

	// Wait for the queue to drain, so the nudge is not refused for room too.
	require.Eventually(t, func() bool { return inst.QueueDepth() == 0 },
		2*time.Second, 5*time.Millisecond, "the machine never drained")
	require.Equal(t, "idle", mustState(t, inst), "the refused event must not have run")

	// The expression is still true; re-evaluating it has to fire the event that
	// was refused.
	_, err = nudge.Set(context.Background(), []cty.Value{cty.True})
	require.NoError(t, err)

	require.Eventually(t, func() bool { return mustState(t, inst) == "fired" },
		2*time.Second, 5*time.Millisecond,
		"the refused event never fired again, so its edge was consumed by a refusal")
}

// TestFsm_ReactiveEdgeFromConcurrentSetters makes the same `when` true from
// several goroutines at once. Each Set runs the reactive callback on its own
// goroutine, so the edge has to be claimed atomically: every round is one
// false-to-true edge and must fire exactly one event.
func TestFsm_ReactiveEdgeFromConcurrentSetters(t *testing.T) {
	src := []byte(`
var "go" {
    value = false
}

fsm "m" {
    initial    = "idle"
    queue_size = 1024

    state "idle" {}

    event "fire" {
        when = get(var.go)

        transition "idle" "idle" {}
    }
}
`)
	cfg, diags := NewConfig().WithSources(src).WithLogger(zap.NewNop()).Build()
	require.False(t, diags.HasErrors(), diags.Error())

	inst, err := fsm.GetInstanceFromCapsule(cfg.CtyFsmMap["m"])
	require.NoError(t, err)
	goVar := varFromFsmCtxConfig(t, cfg, "go")

	for _, s := range cfg.Startables {
		require.NoError(t, s.Start())
	}
	t.Cleanup(func() {
		for i := len(cfg.Stoppables) - 1; i >= 0; i-- {
			cfg.Stoppables[i].Stop()
		}
	})

	const rounds, setters = 100, 8
	for range rounds {
		start := make(chan struct{})
		var wg sync.WaitGroup
		for range setters {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, err := goVar.Set(context.Background(), []cty.Value{cty.True})
				assert.NoError(t, err)
			}()
		}
		close(start)
		wg.Wait()

		_, err := goVar.Set(context.Background(), []cty.Value{cty.False})
		require.NoError(t, err)
	}

	count := func() int64 {
		n, err := inst.Count(context.Background())
		require.NoError(t, err)
		return n
	}
	require.Eventually(t, func() bool { return count() >= rounds && inst.QueueDepth() == 0 },
		2*time.Second, 5*time.Millisecond, "edges were lost: %d events for %d edges", count(), rounds)
	assert.Equal(t, int64(rounds), count(), "each false-to-true edge must fire exactly one event")
}

func mustState(t *testing.T, inst *fsm.Instance) string {
	t.Helper()
	state, err := inst.State(context.Background())
	require.NoError(t, err)
	return state
}
