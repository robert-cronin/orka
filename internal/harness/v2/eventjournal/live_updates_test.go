package eventjournal

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	harnessv2 "github.com/orka-agents/orka/internal/harness/v2"
	"github.com/orka-agents/orka/internal/store/storetest"
)

func TestJournalAcceptsLiveUpdatesWithoutPersistingThem(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	eventStore := storetest.NewFakeExecutionEventStore()
	journal := Journal{EventStore: eventStore, MapContext: testMapContext()}
	state, err := journal.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	thought := testUpdateEvent(2, now, harnessv2.UpdateEvent{
		Kind: harnessv2.UpdateAssistantThoughtChunk, AssistantThought: &harnessv2.AssistantMessageChunk{Text: "private reasoning"},
	})
	if appended, isNew, err := state.AppendUpdateIfNew(ctx, thought); err != nil || isNew || appended != nil {
		t.Fatalf("append thought = %#v new=%t err=%v", appended, isNew, err)
	}

	old := "before"
	start := testUpdateEvent(3, now.Add(time.Millisecond), harnessv2.UpdateEvent{Kind: harnessv2.UpdateToolCall, ToolCall: &harnessv2.ToolCallUpdate{
		ToolCallID: "tool-1", Title: "Edit file", Kind: "edit", Status: harnessv2.ToolCallStatusPending, Name: "edit_file",
		RawInput: json.RawMessage(`{"path":"/w/a"}`), Diffs: []harnessv2.ToolCallDiff{{Path: "a", OldText: &old, NewText: "after"}},
	}})
	if _, isNew, err := state.AppendUpdateIfNew(ctx, start); err != nil || !isNew {
		t.Fatalf("append tool start new=%t err=%v", isNew, err)
	}
	inputOnly := testUpdateEvent(4, now.Add(2*time.Millisecond), harnessv2.UpdateEvent{Kind: harnessv2.UpdateToolCallUpdate, ToolCall: &harnessv2.ToolCallUpdate{
		ToolCallID: "tool-1", Status: harnessv2.ToolCallStatusInProgress, RawInput: json.RawMessage(`{"path":"/w/b"}`),
	}})
	if appended, isNew, err := state.AppendUpdateIfNew(ctx, inputOnly); err != nil || isNew || appended != nil {
		t.Fatalf("a live-only update after the start was persisted: %#v new=%t err=%v", appended, isNew, err)
	}
	done := testUpdateEvent(5, now.Add(3*time.Millisecond), harnessv2.UpdateEvent{Kind: harnessv2.UpdateToolCallUpdate, ToolCall: &harnessv2.ToolCallUpdate{
		ToolCallID: "tool-1", Status: harnessv2.ToolCallStatusCompleted,
	}})
	if _, isNew, err := state.AppendUpdateIfNew(ctx, done); err != nil || !isNew {
		t.Fatalf("append tool completion new=%t err=%v", isNew, err)
	}

	listed := listJournalEvents(t, ctx, eventStore)
	if len(listed) != 2 {
		t.Fatalf("persisted %d events, want the tool start and completion", len(listed))
	}
	var persisted strings.Builder
	for _, event := range listed {
		persisted.WriteString(event.Summary)
		persisted.Write(event.Content)
		persisted.WriteString(event.ContentText)
	}
	for _, liveOnly := range []string{"private reasoning", "/w/b", "after", "before"} {
		if strings.Contains(persisted.String(), liveOnly) {
			t.Fatalf("persisted events carry live-only %q: %s", liveOnly, persisted.String())
		}
	}
}

func TestJournalRejectsInvalidAssistantChunksBeforeBinding(t *testing.T) {
	t.Parallel()
	base := testUpdateEvent(2, time.Now().UTC(), harnessv2.UpdateEvent{
		Kind: harnessv2.UpdateAssistantMessageChunk, AssistantMessage: &harnessv2.AssistantMessageChunk{Text: "hello"},
	})
	for _, tc := range []struct {
		name   string
		change func(*harnessv2.Event)
	}{
		{"protocol", func(e *harnessv2.Event) { e.Protocol = "unsupported" }},
		{"event type", func(e *harnessv2.Event) { e.Type = harnessv2.EventCompleted }},
		{"identity", func(e *harnessv2.Event) { e.Identity.RequestDigest = "" }},
		{"empty message", func(e *harnessv2.Event) { e.Update.AssistantMessage = &harnessv2.AssistantMessageChunk{} }},
		{"thought with wrong payload", func(e *harnessv2.Event) { e.Update.Kind = harnessv2.UpdateAssistantThoughtChunk }},
		{"mixed payload", func(e *harnessv2.Event) { e.Update.AssistantThought = &harnessv2.AssistantMessageChunk{Text: "extra"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := &State{journal: Journal{MapContext: testMapContext()}}
			event := base
			update := *base.Update
			event.Update = &update
			tc.change(&event)
			if _, _, err := state.AppendUpdateIfNew(t.Context(), event); err == nil {
				t.Fatal("accepted invalid chunk")
			}
			if state.promptIdentity.promptValid() || state.processedSequence != 0 {
				t.Fatal("invalid chunk changed prompt binding or sequence")
			}
		})
	}
}

func TestJournalAssistantChunkReplayPreservesPromptAndSequence(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	eventStore := storetest.NewFakeExecutionEventStore()
	state, err := (Journal{EventStore: eventStore, MapContext: testMapContext()}).Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	message := testUpdateEvent(2, now, harnessv2.UpdateEvent{
		Kind: harnessv2.UpdateAssistantMessageChunk, AssistantMessage: &harnessv2.AssistantMessageChunk{Text: "hello"},
	})
	thought := testUpdateEvent(3, now, harnessv2.UpdateEvent{
		Kind: harnessv2.UpdateAssistantThoughtChunk, AssistantThought: &harnessv2.AssistantMessageChunk{Text: "thinking"},
	})
	for _, chunk := range []harnessv2.Event{message, thought, message, thought} {
		if row, added, err := state.AppendUpdateIfNew(ctx, chunk); err != nil || added || row != nil || !state.HasUpdate(chunk) {
			t.Fatalf("append chunk %d: added=%t err=%v", chunk.Identity.Sequence, added, err)
		}
	}
	invalid := thought
	invalid.Identity.RequestDigest = ""
	if _, _, err := state.AppendUpdateIfNew(ctx, invalid); err == nil {
		t.Fatal("skipped validation on a duplicate")
	}
	other := message
	other.Identity.PromptID = "other-prompt"
	other.Identity.Sequence = 4
	if _, _, err := state.AppendUpdateIfNew(ctx, other); err == nil {
		t.Fatal("accepted a chunk from another prompt")
	}
	if state.processedSequence != 3 || !state.HasUpdate(thought) || state.HasUpdate(other) {
		t.Fatal("replay or invalid chunk changed prompt binding or sequence")
	}
	if got := len(listJournalEvents(t, ctx, eventStore)); got != 0 {
		t.Fatalf("persisted %d live chunks", got)
	}
}
