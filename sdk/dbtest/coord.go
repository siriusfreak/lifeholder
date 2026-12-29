package dbtest

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Every checkout's `go test ./...` runs one process per package, and all of them share the one
// test server. Two kinds of cross-process state live in session-level advisory locks on a single
// coordination connection per process (to the maintenance database, as the superuser):
//
//   - template leases (leaseTemplate): a template in use is never dropped as stale;
//   - connection slots (acquireSlot): at most N processes hold test databases at once, N derived
//     from max_connections, so a burst of packages cannot exhaust the server ("too many clients",
//     "remaining connection slots are reserved") halfway through a test.
//
// Postgres drops the locks with the connection, so a crashed process frees everything it held.
type coordConn struct {
	conn   *pgx.Conn
	leased map[string]bool
	slot   int // held slot, -1 when none
	refs   int // live test databases of this process using the slot
	slots  int // slot count, read once from the server
}

var (
	coordMu sync.Mutex
	coord   *coordConn
)

// withCoord runs fn on the coordination connection under coordMu, (re)connecting when needed. A
// lost connection lost its locks too, so the bookkeeping starts over.
func withCoord(ctx context.Context, super string, fn func(*coordConn) error) error {
	coordMu.Lock()
	defer coordMu.Unlock()
	if coord != nil && coord.conn.IsClosed() {
		coord = nil
	}
	if coord == nil {
		c, err := connectAdmin(ctx, super)
		if err != nil {
			return fmt.Errorf("dbtest coordination connection: %w", err)
		}
		coord = &coordConn{conn: c, leased: map[string]bool{}, slot: -1}
	}
	return fn(coord)
}

// slotClass is the key space of slots (a variable only so tests can use a private one).
var slotClass = "lifeholder.dbtest.slot"

// perProcessConns is what one test process may hold at a time: the coordination connection, an
// admin connection, the app pool (4) and the system pool (2) of New, plus a River client or a
// second database now and then.
const perProcessConns = 10

// EnvSlots overrides the slot count (processes that may hold test databases at once).
const EnvSlots = "LIFEHOLDER_TEST_DB_SLOTS"

func slotCount(ctx context.Context, c *pgx.Conn) int {
	if n, err := strconv.Atoi(os.Getenv(EnvSlots)); err == nil && n > 0 {
		return n
	}
	var maxConns, reserved int
	err := c.QueryRow(ctx, `SELECT current_setting('max_connections')::int,
		current_setting('superuser_reserved_connections')::int`).Scan(&maxConns, &reserved)
	if err != nil {
		return 4
	}
	// Leave room for psql sessions, the template build and anything else on the server.
	return max(2, (maxConns-reserved-10)/perProcessConns)
}

// slotWait bounds one blocking wait for a busy slot; the waiter then rescans all slots, in case a
// different one came free first.
const slotWait = 5 * time.Second

// acquireSlot blocks until this process holds a connection slot and releases it at the test's
// cleanup once the process has no live test database left. The slot is per process, never per
// test, so a test that opens two databases cannot deadlock against others.
//
// Waiting is fair: when every slot is taken, the waiter queues on one of them with a blocking
// pg_advisory_lock. Postgres grants a lock to its queued waiters before a new pg_try_advisory_lock
// (a try conflicts with waiters, not only with holders), so a package that frees its slot after a
// test cannot grab it straight back for its next test while another package waits; packages take
// turns test by test instead of one package keeping a slot until it finishes.
func acquireSlot(t testing.TB, super string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	for attempt := 0; ; attempt++ {
		var held *coordConn
		err := withCoord(ctx, super, func(c *coordConn) error {
			ok, err := c.takeSlot(ctx, attempt)
			if ok {
				held = c
			}
			return err
		})
		if err != nil {
			t.Fatalf("dbtest: acquire connection slot: %v", err)
		}
		if held != nil {
			t.Cleanup(func() { releaseSlot(held) })
			return
		}
		if ctx.Err() != nil {
			t.Fatalf("dbtest: no connection slot free after 8 minutes (%s=%s)", EnvSlots, os.Getenv(EnvSlots))
		}
	}
}

// takeSlot takes a reference on the held slot, or a free slot, or else waits up to slotWait in the
// queue of one slot (rotating with attempt). It reports whether this process now holds a slot.
func (c *coordConn) takeSlot(ctx context.Context, attempt int) (bool, error) {
	if c.slot >= 0 {
		c.refs++
		return true, nil
	}
	if c.slots == 0 {
		c.slots = slotCount(ctx, c.conn)
	}
	for i := range c.slots {
		var ok bool
		if err := c.conn.QueryRow(ctx, "SELECT pg_try_advisory_lock(hashtext($1), $2)", slotClass, i).Scan(&ok); err != nil {
			return false, err
		}
		if ok {
			c.slot, c.refs = i, 1
			return true, nil
		}
	}
	i := (int(c.conn.PgConn().PID()) + attempt) % c.slots
	if _, err := c.conn.Exec(ctx, fmt.Sprintf("SET lock_timeout = %d", slotWait.Milliseconds())); err != nil {
		return false, err
	}
	_, err := c.conn.Exec(ctx, "SELECT pg_advisory_lock(hashtext($1), $2)", slotClass, i)
	if _, rerr := c.conn.Exec(ctx, "RESET lock_timeout"); rerr != nil && err == nil {
		// Without the reset a later lease could time out; drop the connection (and the lock).
		_ = c.conn.Close(ctx)
		return false, nil
	}
	switch {
	case err == nil:
		c.slot, c.refs = i, 1
		return true, nil
	case isCode(err, "55P03"), ctx.Err() != nil: // lock_timeout, or the caller's deadline
		return false, nil
	default:
		return false, err
	}
}

// releaseSlot drops a reference taken on c. A reference taken on an earlier coordination
// connection is void: that connection's locks went with it, and the counts started over.
func releaseSlot(c *coordConn) {
	coordMu.Lock()
	defer coordMu.Unlock()
	if coord != c || c.slot < 0 {
		return
	}
	if c.refs--; c.refs > 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := c.conn.Exec(ctx, "SELECT pg_advisory_unlock(hashtext($1), $2)", slotClass, c.slot); err != nil {
		// Unlocking failed, so the connection is in doubt; closing it releases every lock it held.
		// ensureTemplate re-leases its template on the next use, on a new connection.
		_ = c.conn.Close(ctx)
		coord = nil
		return
	}
	c.slot = -1
}
