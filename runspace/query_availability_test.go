package runspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/messages"
)

func TestQueryAvailableRunspaces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		transport := newMockTransport()
		pool := New(transport, uuid.New())
		pool.ResumeOpened()
		defer pool.cancel()
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		query := func() <-chan int {
			result := make(chan int, 1)
			go func() {
				count, err := pool.QueryAvailableRunspaces(ctx)
				if err != nil {
					t.Errorf("query: %v", err)
				}
				result <- count
			}()
			synctest.Wait()
			return result
		}
		checkRequest := func(id int64) {
			m, err := transport.readMessage()
			if err != nil {
				t.Fatal(err)
			}
			expected := messages.NewGetAvailableRunspaces(pool.ID(), id)
			if m.Type != expected.Type || string(m.Data) != string(expected.Data) {
				t.Fatalf("unexpected request %s", m.Data)
			}
		}
		reply := func(data string) {
			m := &messages.Message{Type: messages.MessageTypeRunspaceAvailability, Data: []byte(data)}
			if _, err := pool.dispatchPoolMessage(ctx, m); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		if err := pool.SendGetAvailableRunspaces(ctx); err != nil {
			t.Fatal(err)
		}
		checkRequest(1)
		first := query()
		checkRequest(2)
		second := query()
		checkRequest(3)
		const wire = "<Obj RefId=\"0\"><MS>%s<I64 N=\"ci\">%d</I64></MS></Obj>"
		const zero = "<I64 N=\"SetMinMaxRunspacesResponse\">0</I64>"
		reply(fmt.Sprintf(wire, zero, 1))
		reply("<I64>2</I64>")
		reply(fmt.Sprintf(wire, "<B N=\"SetMinMaxRunspacesResponse\">true</B>", 2))
		invalid := fmt.Sprintf(wire, "<I64 N=\"SetMinMaxRunspacesResponse\">-1</I64>", 2)
		if _, err := parseRunspaceAvailability([]byte(invalid)); err == nil {
			t.Fatal("negative count accepted")
		}
		if len(first)+len(second) != 0 {
			t.Fatal("unrelated or invalid reply completed a query")
		}
		reply(fmt.Sprintf(wire, zero, 3))
		if len(second) != 1 || <-second != 0 || len(first) != 0 {
			t.Fatal("busy reply did not reach only the matching caller")
		}
		reply(fmt.Sprintf(wire, "<I64 N=\"SetMinMaxRunspacesResponse\">4</I64>", 2))
		if len(first) != 1 || <-first != 4 || pool.AvailableRunspaces() != 4 {
			t.Fatal("first reply or cached count lost")
		}
	})
}

func TestAvailabilityQueryLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pool := New(newMockTransport(), uuid.New())
		if _, err := pool.QueryAvailableRunspaces(t.Context()); !errors.Is(err, ErrNotOpen) {
			t.Fatalf("before open: %v", err)
		}
		pool.ResumeOpened()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := pool.QueryAvailableRunspaces(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("no reply: %v", err)
		}
		if len(pool.availabilityQueries) != 0 {
			t.Fatal("timed-out request still registered")
		}
		result := make(chan error, 1)
		go func() { _, err := pool.QueryAvailableRunspaces(t.Context()); result <- err }()
		synctest.Wait()
		late := []byte("<Obj RefId=\"0\"><MS><I64 N=\"ci\">1</I64><I64 N=\"SetMinMaxRunspacesResponse\">2</I64></MS></Obj>")
		if _, err := pool.dispatchPoolMessage(t.Context(), &messages.Message{Type: messages.MessageTypeRunspaceAvailability, Data: late}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(result) != 0 {
			t.Fatal("late reply completed next request")
		}
		if err := pool.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(result) != 1 || <-result == nil {
			t.Fatal("close did not release outstanding query")
		}
	})
}

func TestAvailabilityQueryWriteError(t *testing.T) {
	pool := New(failingConnectTransport{}, uuid.New())
	pool.ResumeOpened()
	defer pool.cancel()
	if _, err := pool.QueryAvailableRunspaces(t.Context()); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("write error: %v", err)
	}
	if len(pool.availabilityQueries) != 0 {
		t.Fatal("failed request still registered")
	}
}

func requestControl(t *testing.T, tr *mockTransport, do func() (bool, error), want *messages.Message) <-chan bool {
	result := make(chan bool, 1)
	go func() {
		ok, err := do()
		if err != nil {
			t.Errorf("request: %v", err)
		}
		result <- ok
	}()
	synctest.Wait()
	got, err := tr.readMessage()
	if err != nil {
		t.Fatal(err)
	}
	if got.Type != want.Type || got.RunspaceID != want.RunspaceID || string(got.Data) != string(want.Data) {
		t.Fatalf("request = %+v, want %+v", got, want)
	}
	return result
}

func TestRunspaceControlReplies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := newMockTransport()
		p := New(tr, uuid.New())
		defer p.cancel()
		p.serverProtocolVersion = "2.3"
		p.ResumeOpened()
		p.updateAvailability(2)
		ctx := t.Context()
		maxMsg, err := messages.NewSetMaxRunspaces(p.ID(), 1, 6)
		if err != nil {
			t.Fatal(err)
		}
		minMsg, err := messages.NewSetMinRunspaces(p.ID(), 2, 3)
		if err != nil {
			t.Fatal(err)
		}
		maxResult := requestControl(t, tr, func() (bool, error) { return p.UpdateMaxRunspaces(ctx, 6) }, maxMsg)
		minResult := requestControl(t, tr, func() (bool, error) { return p.UpdateMinRunspaces(ctx, 3) }, minMsg)
		reset := requestControl(t, tr, func() (bool, error) { return p.ResetRunspaceState(ctx) }, messages.NewResetRunspaceState(p.ID(), 3))
		reply := func(ci int, tag, value string) {
			data := fmt.Sprintf(`<Obj RefId="0"><MS><I64 N="ci">%d</I64><%s N="SetMinMaxRunspacesResponse">%s</%s></MS></Obj>`, ci, tag, value, tag)
			if _, err := p.dispatchPoolMessage(ctx, &messages.Message{Type: messages.MessageTypeRunspaceAvailability, Data: []byte(data)}); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		reply(2, "I64", "7") // Numeric replies cannot satisfy a control request.
		reply(8, "B", "true")
		reply(3, "B", "true")
		if len(reset) != 1 || !<-reset || len(minResult)+len(maxResult) != 0 {
			t.Fatal("control reply did not reach only its caller")
		}
		reply(1, "B", "true")
		reply(2, "B", "false")
		reply(2, "B", "true")
		if len(maxResult) != 1 || !<-maxResult || len(minResult) != 1 || <-minResult {
			t.Fatal("incorrect limits result")
		}
		if a, total := p.RunspaceUtilization(); a != 2 || total != 6 || p.negotiatedMinRunspaces != 0 || len(p.availabilityQueries) != 0 {
			t.Fatalf("after resize: available=%d total=%d min=%d pending=%d", a, total, p.negotiatedMinRunspaces, len(p.availabilityQueries))
		}
	})
}

func TestRunspaceControlLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := New(newMockTransport(), uuid.New())
		ctx := t.Context()
		if _, err := p.UpdateMinRunspaces(ctx, 1); !errors.Is(err, ErrNotOpen) {
			t.Fatalf("before open: %v", err)
		}
		p.ResumeOpened()
		for _, version := range []string{"", "2.2", "2.02"} {
			p.serverProtocolVersion = version
			if _, err := p.ResetRunspaceState(ctx); !errors.Is(err, errors.ErrUnsupported) {
				t.Fatalf("reset with PSRP %q: %v", version, err)
			}
		}
		if _, err := p.UpdateMaxRunspaces(ctx, 0); err == nil {
			t.Fatal("zero limit accepted")
		}
		deadline, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if _, err := p.UpdateMinRunspaces(deadline, 1); !errors.Is(err, context.DeadlineExceeded) || len(p.availabilityQueries) != 0 {
			t.Fatalf("timeout: %v, pending=%d", err, len(p.availabilityQueries))
		}
		if err := p.SendGetAvailableRunspaces(ctx); err != nil || len(p.availabilityQueries) != 1 {
			t.Fatalf("asynchronous registration: %v, pending=%d", err, len(p.availabilityQueries))
		}
		if err := p.Close(ctx); err != nil || len(p.availabilityQueries) != 0 {
			t.Fatalf("closing: %v, pending=%d", err, len(p.availabilityQueries))
		}
	})
}
