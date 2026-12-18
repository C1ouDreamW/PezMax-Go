package assistant

import (
	"errors"
	"sort"
	"sync"
	"testing"
)

func TestConcurrentBeginTurnAllowsExactlyOneWriter(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn)
	conv, _ := store.CreateConversation(7, "")

	type outcome struct {
		requestID string
		accepted  TurnAccepted
		err       error
	}
	start := make(chan struct{})
	results := make(chan outcome, 2)
	var wg sync.WaitGroup
	for _, requestID := range []string{"r-a", "r-b"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			<-start
			accepted, err := store.BeginTurn(7, conv.ID, TurnRequest{
				RequestID: id, BaseVersion: 1, Text: "并发请求 " + id,
			})
			results <- outcome{requestID: id, accepted: accepted, err: err}
		}(requestID)
	}
	close(start)
	wg.Wait()
	close(results)

	winners, busy := 0, 0
	winner := ""
	for result := range results {
		switch {
		case result.err == nil:
			winners++
			winner = result.requestID
			if result.accepted.Generation != 1 || result.accepted.Version != 2 {
				t.Fatalf("winner accepted = %#v", result.accepted)
			}
		case errors.Is(result.err, ErrBusy):
			busy++
		default:
			t.Errorf("unexpected concurrent begin error: %v", result.err)
		}
	}
	if winners != 1 || busy != 1 {
		t.Fatalf("winners=%d busy=%d, want 1 and 1", winners, busy)
	}
	final, err := store.GetConversation(7, conv.ID)
	if err != nil || final.State != ConversationStateRunning || final.Version != 2 ||
		final.Generation != 1 || final.LastSeq != 2 || final.ActiveRequestID != winner {
		t.Fatalf("final conversation = %#v err=%v winner=%s", final, err, winner)
	}
	conn.mu.Lock()
	requestCount := len(conn.requests)
	eventCount := len(conn.events[conv.ID])
	conn.mu.Unlock()
	if requestCount != 1 || eventCount != 2 {
		t.Fatalf("request/event counts = %d/%d, want 1/2", requestCount, eventCount)
	}
}

func TestConcurrentSameRequestReplaySharesAcceptedResult(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn)
	conv, _ := store.CreateConversation(7, "")

	start := make(chan struct{})
	results := make(chan TurnAccepted, 4)
	errs := make(chan error, 4)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			accepted, err := store.BeginTurn(7, conv.ID, TurnRequest{
				RequestID: "same-r", BaseVersion: 1, Text: "同一请求",
			})
			results <- accepted
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("same request replay error: %v", err)
		}
	}
	replayedCount, freshCount := 0, 0
	for accepted := range results {
		if accepted.Generation != 1 || accepted.Version != 2 {
			t.Fatalf("accepted replay = %#v", accepted)
		}
		if accepted.Replayed {
			replayedCount++
		} else {
			freshCount++
		}
	}
	if freshCount != 1 || replayedCount != 3 {
		t.Fatalf("fresh=%d replayed=%d, want 1 and 3", freshCount, replayedCount)
	}
	final, _ := store.GetConversation(7, conv.ID)
	if final.Version != 2 || final.Generation != 1 || final.LastSeq != 2 {
		t.Fatalf("replay changed lease: %#v", final)
	}
	conn.mu.Lock()
	requestCount := len(conn.requests)
	eventCount := len(conn.events[conv.ID])
	conn.mu.Unlock()
	if requestCount != 1 || eventCount != 2 {
		t.Fatalf("request/event counts = %d/%d, want 1/2", requestCount, eventCount)
	}
}

func TestConcurrentPublishDistinctAndDuplicateEvents(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn)
	conv, _ := store.CreateConversation(7, "")
	accepted := mustBeginTurn(t, store, 7, conv.ID, "r1", 1, "并发发布")

	type publishOutcome struct {
		event   PublicEvent
		created bool
		err     error
	}
	runPublish := func(inputs []EventInput) []publishOutcome {
		start := make(chan struct{})
		results := make(chan publishOutcome, len(inputs))
		var wg sync.WaitGroup
		for _, input := range inputs {
			wg.Add(1)
			go func(eventInput EventInput) {
				defer wg.Done()
				<-start
				event, created, err := store.Publish(7, conv.ID, "r1", accepted.Generation, eventInput)
				results <- publishOutcome{event: event, created: created, err: err}
			}(input)
		}
		close(start)
		wg.Wait()
		close(results)
		outcomes := make([]publishOutcome, 0, len(inputs))
		for result := range results {
			outcomes = append(outcomes, result)
		}
		return outcomes
	}

	distinct := runPublish([]EventInput{
		{SourceEventID: "d1", Kind: EventKindMessage, Payload: map[string]any{"role": "assistant", "text": "一"}},
		{SourceEventID: "d2", Kind: EventKindProgress, Payload: map[string]any{"code": "reading", "label": "二", "state": "running"}},
	})
	seqs := make([]int64, 0, len(distinct))
	for _, outcome := range distinct {
		if outcome.err != nil || !outcome.created {
			t.Fatalf("distinct publish outcome = %#v", outcome)
		}
		seqs = append(seqs, outcome.event.Seq)
	}
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
	if len(seqs) != 2 || seqs[0] != 3 || seqs[1] != 4 {
		t.Fatalf("distinct publish seqs = %v, want [3 4]", seqs)
	}
	afterDistinct, _ := store.GetConversation(7, conv.ID)
	if afterDistinct.LastSeq != 4 || afterDistinct.Version != 4 {
		t.Fatalf("after distinct publishes = %#v", afterDistinct)
	}

	same := EventInput{SourceEventID: "same", Kind: EventKindMessage,
		Payload: map[string]any{"role": "assistant", "text": "去重"}}
	duplicates := runPublish([]EventInput{same, same})
	createdCount, duplicateCount := 0, 0
	var duplicateSeq int64
	for _, outcome := range duplicates {
		if outcome.err != nil {
			t.Fatalf("duplicate publish error: %v", outcome.err)
		}
		duplicateSeq = outcome.event.Seq
		if outcome.created {
			createdCount++
		} else {
			duplicateCount++
		}
	}
	if createdCount != 1 || duplicateCount != 1 || duplicateSeq != 5 {
		t.Fatalf("duplicate publish created=%d duplicate=%d seq=%d", createdCount, duplicateCount, duplicateSeq)
	}
	afterDuplicate, _ := store.GetConversation(7, conv.ID)
	if afterDuplicate.LastSeq != 5 || afterDuplicate.Version != 5 {
		t.Fatalf("after duplicate publish = %#v", afterDuplicate)
	}
	conn.mu.Lock()
	eventCount := len(conn.events[conv.ID])
	conn.mu.Unlock()
	if eventCount != 5 {
		t.Fatalf("stored event count = %d, want 5", eventCount)
	}
}

func TestConcurrentStopAndPublishKeepSequenceConsistent(t *testing.T) {
	conn := newFakeConn()
	store := mustStore(t, conn)
	conv, _ := store.CreateConversation(7, "")
	accepted := mustBeginTurn(t, store, 7, conv.ID, "r1", 1, "停止与发布竞态")

	start := make(chan struct{})
	var wg sync.WaitGroup
	var stopErr, publishErr error
	var created bool
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, stopErr = store.Stop(7, conv.ID, "r1", accepted.Generation)
	}()
	go func() {
		defer wg.Done()
		<-start
		_, created, publishErr = store.Publish(7, conv.ID, "r1", accepted.Generation, EventInput{
			SourceEventID: "race-progress", Kind: EventKindProgress,
			Payload: map[string]any{"code": "searching", "label": "竞态", "state": "running"},
		})
	}()
	close(start)
	wg.Wait()

	if stopErr != nil {
		t.Fatalf("stop error: %v", stopErr)
	}
	if publishErr != nil && !errors.Is(publishErr, ErrStale) {
		t.Fatalf("publish race error = %v, want nil or ErrStale", publishErr)
	}
	final, err := store.GetConversation(7, conv.ID)
	if err != nil || final.State != ConversationStateIdle || final.ActiveRequestID != "" ||
		final.Generation != 1 {
		t.Fatalf("final state after race = %#v err=%v", final, err)
	}
	if final.Version != final.LastSeq || final.LastSeq != 3 && final.LastSeq != 4 {
		t.Fatalf("inconsistent version/lastSeq after race: %#v created=%v", final, created)
	}
	page, err := store.ListEvents(7, conv.ID, 0, 100)
	if err != nil || int64(len(page.Events)) != final.LastSeq || final.LastSeq > 4 {
		t.Fatalf("events after race = %#v final=%#v err=%v", page, final, err)
	}
	for index, event := range page.Events {
		if event.Seq != int64(index+1) {
			t.Fatalf("non-contiguous event seq at %d: %#v", index, event)
		}
	}
	if created && final.LastSeq != 4 {
		t.Fatalf("created publish but lastSeq=%d, want 4", final.LastSeq)
	}
	if !created && final.LastSeq != 3 {
		t.Fatalf("rejected publish but lastSeq=%d, want 3", final.LastSeq)
	}
}
