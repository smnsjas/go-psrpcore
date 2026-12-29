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
		reply(fmt.Sprintf(wire, "<I64 N=\"SetMinMaxRunspacesResponse\">-1</I64>", 2))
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
