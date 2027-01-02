// SPDX-License-Identifier: MIT

package plus

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// Defaults of SubscribeConfig.
const (
	DefaultCycle         = time.Second
	DefaultCheckInterval = 10 * time.Second
	DefaultQueue         = 16
)

// Limits of a subscription.
const (
	minCycle         = 100 * time.Millisecond // CPUs refuse 20 ms, and 100 ms is said to be the least
	maxCycle         = time.Hour
	minCheckInterval = time.Second
	maxCheckTime     = time.Minute
	minQueue         = 3 // see shorten
	maxQueue         = 1024
	maxSubscriptions = 16 // of one session
	// maxNotified bounds the values of one notification, so that it fits in a message.
	maxNotified = 32 << 10
	recordHead  = 16 // the most octets in front of a value there
	// maxQueued bounds what the values of a full queue take in memory. A Date has 2 octets
	// in the notification and 24 here, so maxNotified alone would not do.
	maxQueued  = 16 << 20
	changeHead = 256 // a Change without its value, or with an error in its place
	// maxEarly is how many notifications are kept that come before the reply to the
	// creation. None has more than maxMessage octets.
	maxEarly = 4
	// The ids that a subscription can have. Every recorded one begins with 0x70. Both
	// simulators count from there too, and the one of monindo up to lastID. Blocks, types,
	// areas and the objects of the CPU have other ones, and must never be deleted.
	firstID = 0x70000000
	lastID  = 0x7FFFBFFF
)

// SubscribeConfig says how a CPU looks after the values of a subscription, and what is
// kept of them here. The zero value has the defaults.
type SubscribeConfig struct {
	// Cycle is the time after which the CPU looks at the values again, from 100 ms to
	// one hour, in whole milliseconds. 0 is DefaultCycle. A value that changes and
	// changes back between two looks is not seen. A CPU may refuse a cycle, and the one
	// that it keeps is not reported. Each cycle with a change causes a check, which takes
	// requests: see Subscription.Next.
	Cycle time.Duration

	// CheckInterval is the time after which the names and types of all variables are
	// compared again with what Browse found, whether something has come or not. It is at
	// least one second, and 0 is DefaultCheckInterval. It is for the variables that do not
	// change: a value that comes is checked at once. See Subscription.Next.
	CheckInterval time.Duration

	// Queue is how many updates are kept until Next takes them, from 3 to 1024. 0 is
	// DefaultQueue. Those that wait for their check count too. When there are more, two
	// of the oldest become one, and Update.Dropped counts what was lost by that. With large
	// values fewer are possible: a full queue has 16 MiB at most.
	Queue int
}

func (c SubscribeConfig) check() (SubscribeConfig, error) {
	if c.Cycle == 0 {
		c.Cycle = DefaultCycle
	}
	if c.CheckInterval == 0 {
		c.CheckInterval = DefaultCheckInterval
	}
	if c.Queue == 0 {
		c.Queue = DefaultQueue
	}
	switch {
	case c.Cycle < minCycle || c.Cycle > maxCycle || c.Cycle%time.Millisecond != 0:
		return c, fmt.Errorf("%w: a cycle of %v, and not one of %v to %v in whole milliseconds", ErrConfig, c.Cycle, minCycle, maxCycle)
	case c.CheckInterval < minCheckInterval:
		return c, fmt.Errorf("%w: a check every %v, and not every %v or less often", ErrConfig, c.CheckInterval, minCheckInterval)
	case c.Queue < minQueue || c.Queue > maxQueue:
		return c, fmt.Errorf("%w: a queue of %d updates, and not of %d to %d", ErrConfig, c.Queue, minQueue, maxQueue)
	}
	return c, nil
}

// Update is what a subscription has to tell.
type Update struct {
	// Changes has the variables that have another outcome than before, each once. The
	// first update has all variables, in the order in which they were given. An update
	// without one only tells that something was missed.
	Changes []Change

	// Missed is how many numbers the CPU left out between the notification before and
	// this one. What the notifications with these numbers had is not known. It may be a
	// change that does not come again: read the variables to know their values now.
	Missed uint64

	// Dropped is how many changes were taken out of the queue, because there were too many
	// and a newer one for the same variable was there. The newest one of each variable is
	// never dropped.
	Dropped int

	// Received is when this program got the notification, and the last of them when
	// several became one. Next gives it later, after the check.
	Received time.Time

	// CPUTime is the time in the notification, in UTC, or the zero value when it has none.
	// It is the clock of the CPU, as it is set. The sources do not say of which moment it is.
	CPUTime time.Time
}

// Change is a new outcome for one variable: a value, or the reason why there is none.
//
// Err is a RefusedError when the CPU says that it has no value. Return is a single octet
// then. Whether the value comes back by itself after that is not known. Err matches
// ErrValue when what came is no value of the variable. Parts is always 0: each variable has
// one address.
type Change struct {
	// Index is the position of the variable in the call of Subscribe.
	Index    int
	Variable *Variable
	Result
}

// then returns u and the next update as one.
func (u Update) then(next Update) Update {
	for _, c := range u.Changes {
		if slices.ContainsFunc(next.Changes, func(n Change) bool { return n.Index == c.Index }) {
			next.Dropped++
		} else {
			next.Changes = append(next.Changes, c)
		}
	}
	next.Missed += u.Missed
	next.Dropped += u.Dropped
	if next.CPUTime.IsZero() {
		next.CPUTime = u.CPUTime
	}
	slices.SortFunc(next.Changes, func(a, b Change) int { return a.Index - b.Index })
	return next
}

// LostError is the error of Subscription.Next when the subscription has ended, and updates
// that had come before were not given. Err is why it has ended.
type LostError struct {
	// Changes is how many there were, with those that Update.Dropped would have counted.
	Changes int
	// Missed is what Update.Missed of these updates would have said: how many numbers the
	// CPU had left out.
	Missed uint64
	Err    error
}

func (e *LostError) Error() string {
	text := fmt.Sprintf("%v; changes that had come and were not given: %d", e.Err, e.Changes)
	if e.Missed > 0 {
		text += fmt.Sprintf("; notifications that the CPU had left out: %d", e.Missed)
	}
	return text
}

func (e *LostError) Unwrap() error { return e.Err }

// Subscription is an object in the CPU that sends values when they change. Its methods
// may be called from more than one goroutine.
//
// It ends when Close is called, when its session ends, when the program in the CPU is
// another one, and when the CPU sends something for it that is not expected. It does not
// begin again. Call Close in every case: only that deletes it in the CPU while the session
// goes on.
type Subscription struct {
	s         *Session
	config    SubscribeConfig
	variables []*Variable
	arrivals  chan struct{} // something waits for a check
	news      chan struct{} // there is something for Next
	ready     chan struct{} // closed when every variable has an outcome
	answered  chan struct{} // closed when the reply to the creation has come
	ended     context.Context
	stop      context.CancelFunc

	// Set before the request is sent.
	asked   bool
	number  uint32
	counter byte
	// Set before answered is closed.
	id    uint32 // 0 when there is none that can be deleted
	wrong error  // what is wrong with the reply
	// early has what came before the reply. It belongs to the goroutine that receives.
	early []wire.Response
	// removing is set when the deletion is sent. It is guarded by the mutex of the session.
	removing bool

	closing  sync.Once
	closeErr error

	mu      sync.Mutex
	err     error // set before stop is called
	lost    int   // the changes that were not given
	missed  uint64
	started bool
	last    uint32 // the number of the last notification
	heard   time.Time
	good    []bool // the variables that have had a value
	first   Update // what came before ready
	waiting int    // the variables that have no outcome yet
	// queue has the oldest update first. Next may give the first ones, up to confirmed. Those
	// from there to marked had come when the check began that is under way, which is for them.
	// The others wait for the next one.
	queue             []Update
	confirmed, marked int
}

// Subscribe asks the CPU to send the values of variables when they change, and waits for
// the first value of each. It returns ErrStale and the like for all of them together: a
// subscription is for the program that Browse found, and not for a part of it.
//
//	sub, err := session.Subscribe(ctx, plus.SubscribeConfig{}, speed, name)
//	if err != nil {
//		return err
//	}
//	defer sub.Close()
//	for {
//		update, err := sub.Next(ctx)
//		if err != nil {
//			return err
//		}
//		for _, c := range update.Changes {
//			fmt.Println(c.Variable.Name(), c.Value, c.Err)
//		}
//	}
//
// Every value is checked as those of Session.Read are, before Next gives it: after it had
// come, the CPU described the variable as it did for Browse. See Next.
//
// A variable that is read by its parts, such as a structure, a DTL or an array of texts,
// cannot be in a subscription, and the error matches ErrUnsupported. Give its
// Variable.Parts, or some of them. Each is a variable of its own then: an update has those
// that changed, and two that belong together may come in two updates. An array with an
// address of its own comes as a whole. When the CPU refuses that, the array has the error:
// its elements are not asked for, as Read does.
//
// The variables have to fit in one request, which is about 40, and a session has 16
// subscriptions at most. One that was closed counts until the CPU has said that it deleted
// it. Otherwise, and when the values are too large, also for SubscribeConfig.Queue, the
// error matches ErrLimit. A CPU has limits of its own, and refuses with a RefusedError.
//
// A variable that the CPU refuses has an error in the first update, and does not keep the
// others from coming. When there is no value of any variable, Subscribe fails with the first
// refusal, or else the first error. After a refusal it asks for the access level, and at
// AccessNone the error matches ErrAuthenticationRequired too.
//
// Give ctx a limit: a CPU that takes the subscription and sends nothing is waited for until
// then. ctx is for the start only. When Subscribe fails, it has the CPU delete what may have
// been created. After the end of ctx that is done without waiting for it, and only the log
// says how it went.
//
// The subscription creates one object in the CPU, inside the session. Nothing in the
// program is written.
func (s *Session) Subscribe(ctx context.Context, config SubscribeConfig, variables ...*Variable) (*Subscription, error) {
	u, err := newSubscription(s, config, variables)
	if err != nil {
		return nil, fmt.Errorf("s7commplus: subscribe: %w", err)
	}
	if err := u.start(ctx); err != nil {
		return nil, s.failed(ctx, "subscribe", u.discard(ctx, err))
	}
	return u, nil
}

func newSubscription(s *Session, config SubscribeConfig, variables []*Variable) (*Subscription, error) {
	config, err := config.check()
	if err != nil {
		return nil, err
	}
	if len(variables) == 0 {
		return nil, fmt.Errorf("%w: no variable", ErrConfig)
	}
	request, values, kept := wire.SubscriptionOverhead, 0, 0
	for i, v := range variables {
		switch {
		case v == nil || len(v.steps) == 0:
			return nil, fmt.Errorf("%w: a Variable that Program.Variable did not make", ErrName)
		case v.parts != nil:
			// They change one by one. What is put together from some new and some old ones
			// is a value that never was, and nothing would tell.
			return nil, fmt.Errorf("%w in a subscription: %q has no address of its own; subscribe to its %d parts, which Variable.Parts gives",
				ErrUnsupported, v.name, len(v.parts))
		}
		if request += wire.SubscribedSize(v.address(), uint32(i+1)); request > maxRequestOctets {
			return nil, fmt.Errorf("%w: %d variables, and only the first %d fit in the request for a subscription", ErrLimit, len(variables), i)
		}
		if values += recordHead + v.form.size; values > maxNotified {
			return nil, fmt.Errorf("%w: the values of a subscription can have more than %d octets together", ErrLimit, maxNotified)
		}
		kept += changeHead + v.form.kept
	}
	if most := maxQueued / kept; config.Queue > most {
		return nil, fmt.Errorf("%w: a queue of %d updates with up to %d octets each, which is more than %d together; the most for these variables is %d",
			ErrLimit, config.Queue, kept, maxQueued, most)
	}
	ended, stop := context.WithCancel(context.Background())
	return &Subscription{
		s: s, config: config, variables: slices.Clone(variables),
		arrivals: make(chan struct{}, 1), news: make(chan struct{}, 1), ready: make(chan struct{}), answered: make(chan struct{}),
		ended: ended, stop: stop,
		good: make([]bool, len(variables)), waiting: len(variables),
	}, nil
}

// start creates the subscription, and waits for the first values.
func (u *Subscription) start(ctx context.Context) error {
	s := u.s
	_, _, err := s.ask(ctx, &exchange{function: wire.FuncCreateObject, arrived: u.arrived, early: u.keep}, wire.Version2, func(seq uint16) []byte {
		return wire.CreateSubscription(seq, s.id, s.change(), wire.Subscription{
			Container: s.container, Number: u.number, Counter: u.counter, Cycle: uint32(u.config.Cycle / time.Millisecond),
		}, u.addresses()...)
	}, u.prepare)
	if err != nil {
		return u.refused(ctx, err)
	}
	if u.wrong != nil {
		return u.wrong
	}
	select {
	case <-u.ready:
	case <-u.ended.Done():
		return u.reason()
	case <-s.done:
		return s.Err()
	case <-ctx.Done():
		return fmt.Errorf("%w, and not every variable has a first value", ctx.Err())
	}
	if err := u.nothing(); err != nil {
		return u.refused(ctx, err)
	}
	if err := u.confirm(ctx, true); err != nil {
		return err
	}
	if !s.background(u.watch) {
		<-s.done
		return s.Err()
	}
	return nil
}

func (u *Subscription) addresses() []wire.Address {
	all := make([]wire.Address, len(u.variables))
	for i, v := range u.variables {
		all[i] = v.address()
	}
	return all
}

// prepare is called when it is the turn of the request for the creation.
func (u *Subscription) prepare() error {
	s := u.s
	if s.container == 0 {
		return fmt.Errorf("%w: the CPU named no object for the subscriptions of the session", ErrProtocol)
	}
	s.mu.Lock()
	n := len(s.subscriptions) + s.strays
	s.mu.Unlock()
	if n >= maxSubscriptions {
		return fmt.Errorf("%w: a session has %d subscriptions at most, with those that the CPU did not say it deleted and those whose id could not be used: a new session has none", ErrLimit, maxSubscriptions)
	}
	u.asked, u.number, u.counter = true, s.created, byte(s.created%math.MaxUint8+1)
	s.created++
	return nil
}

// keep gets the notifications that come before the reply to the creation, when no id is
// known yet. No source says whether a CPU sends one. When there are too many, the first ones
// are kept, and the numbers of the others are missing in Update.Missed.
func (u *Subscription) keep(m wire.Response) {
	if len(u.early) < maxEarly {
		u.early = append(u.early, m)
	}
}

// arrived gets the reply to the creation. Notifications can be right behind it, so the id
// has to be known before the next message is looked at. That also holds when nobody waits
// for the reply any more: then the subscription still has to be deleted.
func (u *Subscription) arrived(reply wire.Response) {
	defer close(u.answered)
	if reply.Function != wire.FuncCreateObject {
		return // an error of the CPU, which has no id
	}
	value, id, err := wire.DecodeCreated(reply.Payload)
	if err != nil {
		err = readError(err)
	} else {
		err = u.register(id)
	}
	if err != nil {
		if !value.Failed() { // else the refusal says enough
			u.wrong = err
			u.s.mu.Lock()
			u.s.strays++
			u.s.mu.Unlock()
		}
		return
	}
	for _, m := range u.early {
		if m.Subscription == id {
			u.receive(m)
		}
	}
	u.early = nil
}

// register takes id for that of the subscription, unless it cannot be: then nothing with
// this id may be deleted.
func (u *Subscription) register(id uint32) error {
	s := u.s
	s.mu.Lock()
	defer s.mu.Unlock()
	// When the deletion of another one was sent, and this is its id again, that one is gone.
	if other := s.subscriptions[id]; id == s.id || id == s.container || other != nil && !other.removing {
		return fmt.Errorf("%w: a new subscription with the id 0x%08X of another object", ErrProtocol, id)
	}
	if id < firstID || id > lastID {
		return fmt.Errorf("%w: a new subscription with the id 0x%08X, and all that are known have one from 0x%08X on: please report it, with the CPU and its firmware", ErrProtocol, id, uint32(firstID))
	}
	if s.subscriptions == nil {
		s.subscriptions = map[uint32]*Subscription{}
	}
	s.subscriptions[id], u.id = u, id
	return nil
}

// nothing returns an error when no variable has a value: the first refusal, or the first
// error. What came behind the first values may have ended the subscription already, and then
// it is the reason of that, and the queue is empty.
func (u *Subscription) nothing() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.err != nil {
		return u.err
	}
	if slices.Contains(u.good, true) {
		return nil
	}
	all := u.queue[0].Changes
	return all[max(0, slices.IndexFunc(all, func(c Change) bool { return isRefusal(c.Err) }))].Err
}

// refused adds to a refusal that a login is needed, when the access level says so.
func (u *Subscription) refused(ctx context.Context, err error) error {
	if !isRefusal(err) {
		return err
	}
	needed, ended := newBrowser(u.s).needsLogin(ctx, err)
	if ended != nil {
		return ended
	}
	if needed {
		return loginNeeded(err)
	}
	return err
}

// discard ends a subscription that did not start because of err, and has the CPU delete it.
func (u *Subscription) discard(ctx context.Context, err error) error {
	u.end(err)
	if !u.asked || u.s.Err() != nil {
		return err
	}
	if ctx.Err() != nil {
		u.s.background(func() {
			select {
			case <-u.answered:
				u.removeLater()
			case <-u.s.done:
			}
		})
		return err
	}
	return join(err, u.delete())
}

// delete has the CPU delete the subscription, within the time for closing. When another
// request is under way all that time, the deletion is sent after it, without waiting.
func (u *Subscription) delete() error {
	ctx, cancel := context.WithTimeout(context.Background(), u.s.closeTimeout)
	defer cancel()
	sent, err := u.remove(ctx)
	switch {
	case err == nil:
		return nil
	case !sent && u.s.background(u.removeLater):
		return fmt.Errorf("the subscription is still in the CPU, and the request that deletes it is sent when the one before it is answered: %w", err)
	default:
		return fmt.Errorf("the subscription may be in the CPU until the session ends: %w", u.s.endOr(ctx, err))
	}
}

// removeLater is remove for the background: it ends with the session at the latest.
func (u *Subscription) removeLater() {
	_, err := u.remove(context.Background())
	u.s.log.Debug("s7commplus: subscription deleted in the background", "error", err)
}

// remove asks the CPU to delete the subscription, and reports whether that was sent. Once it
// was, it must not be called again, whatever came: the id may be that of another
// subscription by then.
func (u *Subscription) remove(ctx context.Context) (sent bool, err error) {
	s := u.s
	if u.id == 0 {
		return false, nil
	}
	_, value, err := s.ask(ctx, &exchange{function: wire.FuncDeleteObject, arrived: u.removed}, wire.Version2, func(seq uint16) []byte {
		return wire.DeleteSubscription(seq, s.id, u.id, s.change())
	}, func() error { // it is the turn of this request
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed { // the CPU deletes the subscriptions of a session with it
			return ErrClosed
		}
		sent, u.removing = true, true
		return nil
	})
	if err == nil && value != 0 { // it says something, and not that it did it
		err = &RefusedError{Request: wire.FuncDeleteObject.String(), Return: uint64(value)}
	}
	return sent, err
}

// removed gets the reply to the deletion, also when nobody waits for it any more. Only when
// the CPU says that it deleted the subscription, there is room for another one.
func (u *Subscription) removed(reply wire.Response) {
	if value, err := accepted(wire.FuncDeleteObject, reply); err != nil || value != 0 {
		return
	}
	s := u.s
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.subscriptions, u.id)
}

// notified hands a notification to its subscription. It never waits for a program.
func (s *Session) notified(m wire.Response) {
	s.mu.Lock()
	var early func(wire.Response)
	u := s.subscriptions[m.Subscription]
	if x := s.pending; x != nil && (u == nil || u.removing) { // the id may be a new one's
		early = x.early
	}
	s.mu.Unlock()
	if early != nil {
		early(m)
		return
	}
	if u == nil {
		s.log.Debug("s7commplus: notification ignored", "subscription", m.Subscription)
		return
	}
	u.receive(m)
}

func (u *Subscription) receive(m wire.Response) {
	var n wire.Notification
	err := errCut
	if !m.Cut {
		n, err = wire.DecodeNotification(m.Payload, len(u.variables))
		if err != nil {
			err = readError(err)
		}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	switch {
	case u.err != nil:
		return
	case err != nil:
		u.endLocked(err)
		return
	case n.Counter != u.counter:
		// A CPU may use the id of a deleted subscription again. This is a late one of that.
		u.s.log.Debug("s7commplus: notification ignored, which has the counter of another subscription", "subscription", m.Subscription)
		return
	}
	update := Update{Received: time.Now()}
	if n.Time != 0 {
		update.CPUTime = time.UnixMicro(int64(n.Time)).UTC() // at most 56 bits
	}
	if u.started {
		step := n.Sequence - u.last // it may go from the largest number to 0
		if step == 0 || step > math.MaxInt32 {
			u.endLocked(fmt.Errorf("%w: notification %d after %d", ErrProtocol, n.Sequence, u.last))
			return
		}
		update.Missed = uint64(step - 1)
	}
	u.started, u.last, u.heard = true, n.Sequence, update.Received
	for _, item := range n.Items {
		c := Change{Index: item.Number - 1, Variable: u.variables[item.Number-1]}
		if item.Refused != 0 {
			c.Err = &RefusedError{Request: "a value of the subscription", Return: uint64(item.Refused)}
		} else {
			c.Value, c.Err = c.Variable.form.decode(c.Variable.DataType(), item.Value)
		}
		u.good[c.Index] = u.good[c.Index] || c.Err == nil
		update.Changes = append(update.Changes, c)
	}
	u.add(update)
}

func signal(c chan<- struct{}) {
	select {
	case c <- struct{}{}:
	default: // it is signalled already
	}
}

// add puts an update in the queue, and the first ones together until every variable is in them.
func (u *Subscription) add(update Update) {
	if u.waiting > 0 {
		u.first = u.first.then(update)
		if u.waiting = len(u.variables) - len(u.first.Changes); u.waiting > 0 {
			return
		}
		update, u.first = u.first, Update{}
		defer close(u.ready)
	}
	if len(update.Changes) == 0 && update.Missed == 0 {
		return
	}
	if len(update.Changes) == 0 && u.confirmed == len(u.queue) { // nothing to check, and nothing before it
		u.confirmed++
		u.marked++
		signal(u.news)
	} else {
		signal(u.arrivals)
	}
	if u.queue = append(u.queue, update); len(u.queue) > u.config.Queue {
		u.shorten()
	}
}

// shorten makes one update of the two oldest that have come equally far: both can be given,
// or both are being checked, or both wait for that. Others are not put together, because a
// value would get past its check, or would have to wait for another one each time that
// something comes. With more than minQueue updates there are always two.
func (u *Subscription) shorten() {
	i := u.marked
	switch {
	case u.confirmed >= 2:
		i = 0
	case u.marked-u.confirmed >= 2:
		i = u.confirmed
	}
	u.queue[i+1] = u.queue[i].then(u.queue[i+1])
	u.queue = slices.Delete(u.queue, i, i+1)
	if i < u.confirmed {
		u.confirmed--
	}
	if i < u.marked {
		u.marked--
	}
}

// Next returns the next update, and waits for it. It returns the error of ctx, or the
// reason why the subscription has ended: ErrSubscriptionClosed, that of Session.Err,
// ErrStale, that of a check that could not be made, or an error that matches ErrProtocol or
// ErrLimit.
//
// An update is held back until a check is over that began after it had come. The check is
// the one of Session.Read: it asks the CPU for the names and types of the variables in the
// update, and compares them with what Browse found. So a value that Next gives is as good as
// one that Read gives, with the limits that are written there, and one more: it is not known
// what a CPU sends for a subscription that was there before a change of the program which the
// checks do not see, because the names and types are the same, or are the same again.
//
// There is one check at a time, and what comes while it runs waits for the next one. Each
// takes one request for the name of a data block, one for the types of up to 20 of them,
// and one for each type, one after the other, and the updates come later by that.
//
// When a variable is another one now, is not there or is not understood, the subscription
// ends with ErrStale. When the check does not come to an end, which is so after one minute
// too, it ends with that error. What was held back is not given then, nor after any other
// end: the error is a LostError with the number of these changes, and of the gaps that the
// updates would have told. What had passed its check
// is given first, except after Close, where it is lost too.
//
// That nothing comes does not show that nothing changed: a CPU that forgets a subscription
// does not say so. See LastReceived.
func (u *Subscription) Next(ctx context.Context) (Update, error) {
	for {
		if err := ctx.Err(); err != nil {
			return Update{}, err
		}
		if update, ok, err := u.take(); ok {
			return update, nil
		} else if err != nil {
			return Update{}, fmt.Errorf("s7commplus: subscription: %w", err)
		}
		select {
		case <-u.news:
		case <-u.ended.Done(): // watch sees to that when the session ends
		case <-ctx.Done():
		}
	}
}

// take returns the oldest update that was checked, if there is one, and otherwise why there
// will be none.
func (u *Subscription) take() (update Update, ok bool, err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.confirmed == 0 {
		if u.lost > 0 || u.missed > 0 {
			return Update{}, false, &LostError{Changes: u.lost, Missed: u.missed, Err: u.err}
		}
		return Update{}, false, u.err
	}
	update = u.queue[0]
	u.queue = slices.Delete(u.queue, 0, 1)
	u.marked--
	if u.confirmed--; u.confirmed > 0 {
		signal(u.news) // for another Next that waits
	}
	return update, true, nil
}

// confirm makes a check, and lets Next give what had come before it began. The check is for
// the variables that these updates have, or for all.
func (u *Subscription) confirm(ctx context.Context, all bool) error {
	chosen := make([]bool, len(u.variables))
	u.mu.Lock()
	u.marked = len(u.queue)
	for _, update := range u.queue[u.confirmed:] {
		for _, c := range update.Changes {
			chosen[c.Index] = true
		}
	}
	var variables []*Variable
	for i, v := range u.variables {
		// One that never had a value is not looked at, as Read does not.
		if u.good[i] && (all || chosen[i]) {
			variables = append(variables, v)
		}
	}
	u.mu.Unlock()
	if err := u.check(ctx, variables); err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.confirmed = u.marked // after the end that changes nothing
	signal(u.news)
	return nil
}

// check is the part of Read after the values: it returns ErrStale when the CPU does not
// describe one of the variables as it did for Browse, or does not say how.
func (u *Subscription) check(ctx context.Context, variables []*Variable) error {
	r := newReader(u.s, variables)
	if err := r.describeBlocks(ctx); err != nil {
		return err
	}
	for _, v := range r.variables {
		err := r.confirm(ctx, v)
		switch {
		case err == nil:
			continue
		case errors.Is(err, ErrStale):
		case r.goesOn(err): // the CPU refused the description, or it cannot be read
			err = fmt.Errorf("%w: %w", ErrStale, err)
		default:
			return err
		}
		return fmt.Errorf("%q: %w", v.name, err)
	}
	return nil
}

// watch makes the checks until the subscription or the session ends. An end of the session
// ends the subscription too.
func (u *Subscription) watch() {
	timer := time.NewTimer(u.config.CheckInterval)
	defer timer.Stop()
	for {
		all := false
		select { // at random when more than one is ready, so each has its turn soon
		case <-u.arrivals:
		case <-timer.C:
			all = true
		case <-u.ended.Done():
			return
		case <-u.s.done:
			u.end(u.s.Err())
			return
		}
		ctx, cancel := context.WithTimeout(u.ended, maxCheckTime)
		err := u.confirm(ctx, all)
		if err != nil && ctx.Err() != nil {
			err = fmt.Errorf("the check of the variables took more than %v: %w", maxCheckTime, err)
		}
		cancel()
		if err != nil {
			u.end(err) // without checks there is no subscription
			return
		}
		if all {
			timer.Reset(u.config.CheckInterval)
		}
	}
}

// LastReceived is when the last notification came, also one without a change, and the zero
// value before the first one. CPUs are said to send one in every cycle. Simulators do not,
// so the time alone is no error here: a program that knows its CPU can take it for one.
func (u *Subscription) LastReceived() time.Time {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.heard
}

// reason returns why the subscription has ended, or nil.
func (u *Subscription) reason() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.err
}

func (u *Subscription) end(err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.endLocked(err)
}

// endLocked ends the subscription on this side. Only the first call has an effect. What was
// not checked is lost, and after Close everything.
func (u *Subscription) endLocked(err error) {
	if u.err != nil {
		return
	}
	u.err = err
	if errors.Is(err, ErrSubscriptionClosed) {
		u.confirmed = 0
	}
	for _, update := range u.queue[u.confirmed:] {
		u.lost += len(update.Changes) + update.Dropped
		u.missed += update.Missed
	}
	// A check that is under way finds nothing that it could let through.
	u.queue, u.marked = slices.Delete(u.queue, u.confirmed, len(u.queue)), u.confirmed
	u.stop()
}

// Close ends the subscription, and asks the CPU to delete it. It returns nil when the CPU
// says that it did. Otherwise the subscription may still be there, until the session ends:
// the CPU refused, or did not answer within Config.CloseTimeout, or the session ended
// before. What the CPU still sends for it is ignored. Close asks once, and every later call
// returns the same. When another request of the session is under way for all that time, such
// as one of Browse, the deletion could not be sent yet: the error says so, and it is sent
// after that one without a further call.
//
// Session.Close needs no Close of the subscriptions before it: they are inside the session.
func (u *Subscription) Close() error {
	u.closing.Do(func() {
		u.end(ErrSubscriptionClosed)
		if err := u.delete(); err != nil {
			u.closeErr = fmt.Errorf("s7commplus: close of the subscription: %w", err)
		}
	})
	return u.closeErr
}
