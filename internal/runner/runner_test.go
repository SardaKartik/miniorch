// This file tests the pretend runner (Fake) and the helpers that decide how a job
// ends, directly, without any agent or HTTP.
//
// No test here waits or sleeps. Time is a plain value that we pass in ("it is now
// 10:00:12"), and the endings come from Sequence (a fixed list) or from a coin we
// control, so every result is exact and repeatable.
//
// Run with:
//
//	go test ./internal/runner/
package runner

import (
	"reflect"
	"testing"
	"time"
)

// base is "10:00:00", the moment our fake clock starts at.
var base = time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

// at returns the time that is n seconds after base: at(12) is 10:00:12.
func at(n int) time.Time {
	return base.Add(time.Duration(n) * time.Second)
}

// newFake builds a runner whose jobs take `seconds` seconds, and whose endings come
// from the given list (in order, starting over when it runs out).
func newFake(seconds int, outcomes ...string) *Fake {
	return NewFake(time.Duration(seconds)*time.Second, Sequence(outcomes...))
}

// ---------------------------------------------------------------------------
// Starting, stopping and looking
// ---------------------------------------------------------------------------

// TestNewFakeIsEmpty: a runner that has just been built runs nothing.
func TestNewFakeIsEmpty(t *testing.T) {
	f := newFake(10, Succeeded)

	if len(f.Running()) != 0 {
		t.Errorf("expected nothing running, got %v", f.Running())
	}
	if f.IsRunning("a") {
		t.Error("a job that was never started must not be running")
	}
	if got := f.Collect(at(1000)); len(got) != 0 {
		t.Errorf("expected nothing to collect, got %v", got)
	}
}

// TestStartMakesAJobRunning: after Start the job is running, and others are not.
func TestStartMakesAJobRunning(t *testing.T) {
	f := newFake(10, Succeeded)

	f.Start("a", at(0))

	if !f.IsRunning("a") {
		t.Error("a started job must be running")
	}
	if f.IsRunning("b") {
		t.Error("a job that was not started must not be running")
	}
}

// TestStartTwiceDoesNotRestartTheTimer: the agent sees the same Scheduled job every
// round, so it will call Start again. That must NOT push the end time back. The job
// started at 10:00:00 and takes 10 seconds, so it must still end at 10:00:10 even
// though Start was called again at 10:00:05.
func TestStartTwiceDoesNotRestartTheTimer(t *testing.T) {
	f := newFake(10, Succeeded)

	f.Start("a", at(0))
	f.Start("a", at(5)) // asked again, halfway through

	got := f.Collect(at(10))
	want := []Finished{{Job: "a", Outcome: Succeeded}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the job must still end at second 10, got %v", got)
	}
}

// TestStopRemovesAJob: a stopped job is no longer running, and it never gives a
// result, however long we wait. decide is never asked, because no result is wanted.
func TestStopRemovesAJob(t *testing.T) {
	asked := 0
	f := NewFake(10*time.Second, func() string { asked++; return Failed })
	f.Start("a", at(0))

	f.Stop("a")

	if f.IsRunning("a") {
		t.Error("a stopped job must not be running")
	}
	if got := f.Collect(at(1000)); len(got) != 0 {
		t.Errorf("a stopped job must give no result, got %v", got)
	}
	if asked != 0 {
		t.Errorf("decide must not be asked about a stopped job, it was asked %d times", asked)
	}
}

// TestStopOfAJobThatIsNotRunningDoesNothing: no panic, and other jobs are untouched.
func TestStopOfAJobThatIsNotRunningDoesNothing(t *testing.T) {
	f := newFake(10, Succeeded)
	f.Start("a", at(0))

	f.Stop("ghost")

	if !f.IsRunning("a") {
		t.Error("stopping an unknown job must not affect the others")
	}
}

// TestStopOnlyStopsThatJob: the other jobs keep running and still finish.
func TestStopOnlyStopsThatJob(t *testing.T) {
	f := newFake(10, Succeeded)
	f.Start("a", at(0))
	f.Start("b", at(0))

	f.Stop("a")

	got := f.Collect(at(10))
	want := []Finished{{Job: "b", Outcome: Succeeded}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("only b should finish, got %v", got)
	}
}

// TestRunningIsSortedByName: whatever order the jobs were started in, the list is
// alphabetical, so the answer never changes from one call to the next.
func TestRunningIsSortedByName(t *testing.T) {
	f := newFake(10, Succeeded)
	f.Start("c", at(0))
	f.Start("a", at(0))
	f.Start("b", at(0))

	got := f.Running()

	want := []string{"a", "b", "c"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("expected %v, got %v", want, got)
	}
}

// TestRunningReturnsACopy: changing the list we were given must not change what the
// runner is running.
func TestRunningReturnsACopy(t *testing.T) {
	f := newFake(10, Succeeded)
	f.Start("a", at(0))

	names := f.Running()
	names[0] = "tampered"

	if !f.IsRunning("a") || f.IsRunning("tampered") {
		t.Error("editing the returned list must not change the runner")
	}
}

// ---------------------------------------------------------------------------
// Collecting results
// ---------------------------------------------------------------------------

// TestJobIsNotFinishedBeforeItsTime: one second before the timer rings, nothing is
// reported and the job is still running.
func TestJobIsNotFinishedBeforeItsTime(t *testing.T) {
	f := newFake(10, Succeeded)
	f.Start("a", at(0))

	got := f.Collect(at(9))

	if len(got) != 0 {
		t.Errorf("the job must not be finished at second 9, got %v", got)
	}
	if !f.IsRunning("a") {
		t.Error("the job must still be running")
	}
}

// TestJobFinishesExactlyAtItsEndTime: at the very moment the timer rings the job
// counts as finished (it does not have to wait for the next second).
func TestJobFinishesExactlyAtItsEndTime(t *testing.T) {
	f := newFake(10, Succeeded)
	f.Start("a", at(0))

	got := f.Collect(at(10))

	want := []Finished{{Job: "a", Outcome: Succeeded}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("expected %v, got %v", want, got)
	}
}

// TestJobIsStillCollectedWhenWeLookLate: the agent only looks every few seconds, so
// it often looks AFTER the end time. The job must still be reported.
func TestJobIsStillCollectedWhenWeLookLate(t *testing.T) {
	f := newFake(10, Failed)
	f.Start("a", at(0))

	got := f.Collect(at(100))

	want := []Finished{{Job: "a", Outcome: Failed}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("expected %v, got %v", want, got)
	}
}

// TestFinishedJobIsReportedOnce: the second Collect must not report the same job
// again, and the job is no longer running.
func TestFinishedJobIsReportedOnce(t *testing.T) {
	f := newFake(10, Succeeded)
	f.Start("a", at(0))

	first := f.Collect(at(10))
	second := f.Collect(at(11))

	if len(first) != 1 {
		t.Fatalf("expected the job in the first Collect, got %v", first)
	}
	if len(second) != 0 {
		t.Errorf("the job must not be reported twice, got %v", second)
	}
	if f.IsRunning("a") || len(f.Running()) != 0 {
		t.Error("a finished job must no longer be running")
	}
}

// TestOutcomeComesFromDecide: the runner reports exactly what decide says, for both
// endings.
func TestOutcomeComesFromDecide(t *testing.T) {
	for _, outcome := range []string{Succeeded, Failed} {
		f := newFake(1, outcome)
		f.Start("a", at(0))

		got := f.Collect(at(1))

		want := []Finished{{Job: "a", Outcome: outcome}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("decide said %s, got %v", outcome, got)
		}
	}
}

// TestDecideIsAskedOncePerFinishedJobAndOnlyThen: not when a job starts, not while
// it runs, and not again after it has been reported.
func TestDecideIsAskedOncePerFinishedJobAndOnlyThen(t *testing.T) {
	asked := 0
	f := NewFake(10*time.Second, func() string { asked++; return Succeeded })

	f.Start("a", at(0))
	f.Start("b", at(0))
	f.Start("c", at(0))
	if asked != 0 {
		t.Fatalf("decide must not be asked at Start, asked %d times", asked)
	}

	f.Collect(at(5)) // too early
	if asked != 0 {
		t.Fatalf("decide must not be asked while the jobs are running, asked %d times", asked)
	}

	f.Collect(at(10)) // all three finish
	if asked != 3 {
		t.Fatalf("expected decide to be asked once per job (3), asked %d times", asked)
	}

	f.Collect(at(20)) // nothing left
	if asked != 3 {
		t.Errorf("decide must not be asked again, asked %d times", asked)
	}
}

// TestFinishedJobsAreSortedAndGetTheEndingsInThatOrder: when several jobs finish in
// the same Collect, they come back alphabetically, and the first one gets the first
// ending from decide. (This is why Collect handles jobs in a fixed order.)
func TestFinishedJobsAreSortedAndGetTheEndingsInThatOrder(t *testing.T) {
	f := newFake(10, Succeeded, Failed, Succeeded)
	f.Start("c", at(0))
	f.Start("a", at(0))
	f.Start("b", at(0))

	got := f.Collect(at(10))

	want := []Finished{
		{Job: "a", Outcome: Succeeded},
		{Job: "b", Outcome: Failed},
		{Job: "c", Outcome: Succeeded},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("expected %v, got %v", want, got)
	}
}

// TestEachJobIsJudgedAgainstItsOwnTime: jobs started at different moments finish at
// different moments. A started at second 0 ends at 10, B started at second 5 ends at
// 15. At second 12 only A is done.
func TestEachJobIsJudgedAgainstItsOwnTime(t *testing.T) {
	f := newFake(10, Succeeded)
	f.Start("a", at(0))
	f.Start("b", at(5))

	atTwelve := f.Collect(at(12))
	stillRunning := f.Running()
	atTwenty := f.Collect(at(20))

	if want := []Finished{{Job: "a", Outcome: Succeeded}}; !reflect.DeepEqual(atTwelve, want) {
		t.Errorf("at second 12 only a should finish, got %v", atTwelve)
	}
	if want := []string{"b"}; !reflect.DeepEqual(stillRunning, want) {
		t.Errorf("b should still be running, got %v", stillRunning)
	}
	if want := []Finished{{Job: "b", Outcome: Succeeded}}; !reflect.DeepEqual(atTwenty, want) {
		t.Errorf("at second 20 b should finish, got %v", atTwenty)
	}
}

// TestAJobCanRunAgainAfterItFinished: once a job has been reported, starting a job
// with the same name is a fresh run with a fresh timer.
func TestAJobCanRunAgainAfterItFinished(t *testing.T) {
	f := newFake(10, Succeeded, Failed)
	f.Start("a", at(0))
	f.Collect(at(10)) // first run: Succeeded

	f.Start("a", at(20)) // a new run
	early := f.Collect(at(25))
	late := f.Collect(at(30))

	if len(early) != 0 {
		t.Errorf("the new run must not be finished at second 25, got %v", early)
	}
	if want := []Finished{{Job: "a", Outcome: Failed}}; !reflect.DeepEqual(late, want) {
		t.Errorf("the new run should end at second 30 with the next ending, got %v", late)
	}
}

// TestZeroDurationFinishesAtOnce: a job that takes no time is finished the moment it
// is collected.
func TestZeroDurationFinishesAtOnce(t *testing.T) {
	f := newFake(0, Succeeded)
	f.Start("a", at(0))

	got := f.Collect(at(0))

	if len(got) != 1 {
		t.Errorf("expected the job to finish at once, got %v", got)
	}
}

// TestALongJobNeedsNoWaiting: a 60-second job is "run" in no real time at all. We
// move the clock forward one second at a time and see it finish at second 60 and
// not before. This is what lets the agent keep sending heartbeats: nothing ever
// sleeps inside the runner.
func TestALongJobNeedsNoWaiting(t *testing.T) {
	f := newFake(60, Succeeded)
	f.Start("a", at(0))

	finishedAt := -1
	for second := 1; second <= 100; second++ {
		if got := f.Collect(at(second)); len(got) > 0 {
			finishedAt = second
			break
		}
	}

	if finishedAt != 60 {
		t.Errorf("expected the job to finish at second 60, got %d", finishedAt)
	}
}

// TestFakeWorksThroughTheRunnerInterface: the agent only knows the Runner contract,
// so everything must work through it.
func TestFakeWorksThroughTheRunnerInterface(t *testing.T) {
	var r Runner = newFake(5, Failed)

	r.Start("a", at(0))
	if !r.IsRunning("a") || len(r.Running()) != 1 {
		t.Fatal("the job should be running")
	}
	got := r.Collect(at(5))

	want := []Finished{{Job: "a", Outcome: Failed}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("expected %v, got %v", want, got)
	}
}

// ---------------------------------------------------------------------------
// The rule that turns a coin into an ending
// ---------------------------------------------------------------------------

// TestFromCoinRule: below the fail rate is Failed, otherwise Succeeded. The edges
// matter: a coin that equals the fail rate is NOT below it, so the job succeeds.
func TestFromCoinRule(t *testing.T) {
	cases := []struct {
		name     string
		failRate float64
		coin     float64
		want     string
	}{
		{"fair, low coin fails", 0.5, 0.2, Failed},
		{"fair, high coin succeeds", 0.5, 0.8, Succeeded},
		{"fair, coin equal to the rate succeeds", 0.5, 0.5, Succeeded},
		{"fair, just below the rate fails", 0.5, 0.4999, Failed},
		{"rate 0 never fails, lowest coin", 0, 0, Succeeded},
		{"rate 0 never fails, highest coin", 0, 0.9999, Succeeded},
		{"rate 1 always fails, lowest coin", 1, 0, Failed},
		{"rate 1 always fails, highest coin", 1, 0.9999, Failed},
		{"rate 0.3, coin 0.29 fails", 0.3, 0.29, Failed},
		{"rate 0.3, coin 0.31 succeeds", 0.3, 0.31, Succeeded},
		{"below 0 never fails", -1, 0, Succeeded},
		{"above 1 always fails", 2, 0.9999, Failed},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			decide := fromCoin(c.failRate, func() float64 { return c.coin })

			if got := decide(); got != c.want {
				t.Errorf("failRate %v, coin %v: expected %s, got %s", c.failRate, c.coin, c.want, got)
			}
		})
	}
}

// TestFromCoinTossesOncePerEnding: every ending uses exactly one coin toss.
func TestFromCoinTossesOncePerEnding(t *testing.T) {
	tosses := 0
	decide := fromCoin(0.5, func() float64 { tosses++; return 0.1 })

	decide()
	decide()
	decide()

	if tosses != 3 {
		t.Errorf("expected 3 tosses for 3 endings, got %d", tosses)
	}
}

// TestFromCoinFollowsTheCoinsOwnSequence: a coin that gives 0.1, 0.9, 0.1 gives the
// endings Failed, Succeeded, Failed at a rate of 0.5. The coin decides, in order.
func TestFromCoinFollowsTheCoinsOwnSequence(t *testing.T) {
	values := []float64{0.1, 0.9, 0.1}
	next := 0
	decide := fromCoin(0.5, func() float64 { v := values[next]; next++; return v })

	got := []string{decide(), decide(), decide()}

	want := []string{Failed, Succeeded, Failed}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("expected %v, got %v", want, got)
	}
}

// ---------------------------------------------------------------------------
// Real randomness, and the repeatable kind
// ---------------------------------------------------------------------------

// outcomesOf calls decide n times and returns what it gave.
func outcomesOf(decide func() string, n int) []string {
	got := make([]string, n)
	for i := range got {
		got[i] = decide()
	}
	return got
}

// count returns how many of the outcomes equal `want`.
func count(outcomes []string, want string) int {
	n := 0
	for _, o := range outcomes {
		if o == want {
			n++
		}
	}
	return n
}

// TestSeededOutcomeRepeats: the same seed gives exactly the same endings, so a run
// can be replayed.
func TestSeededOutcomeRepeats(t *testing.T) {
	first := outcomesOf(SeededOutcome(0.5, 42), 100)
	second := outcomesOf(SeededOutcome(0.5, 42), 100)

	if !reflect.DeepEqual(first, second) {
		t.Error("the same seed must give the same endings")
	}
}

// TestDifferentSeedsGiveDifferentEndings: two different seeds do not give the same
// series (over 100 endings the chance of that is about one in 10^30).
func TestDifferentSeedsGiveDifferentEndings(t *testing.T) {
	first := outcomesOf(SeededOutcome(0.5, 1), 100)
	second := outcomesOf(SeededOutcome(0.5, 2), 100)

	if reflect.DeepEqual(first, second) {
		t.Error("different seeds should give different endings")
	}
}

// TestSeededOutcomeRateZeroAndOne: a fail rate of 0 never fails and a fail rate of 1
// always fails, whatever the seed.
func TestSeededOutcomeRateZeroAndOne(t *testing.T) {
	never := outcomesOf(SeededOutcome(0, 7), 500)
	always := outcomesOf(SeededOutcome(1, 7), 500)

	if count(never, Succeeded) != 500 {
		t.Errorf("rate 0 must always succeed, got %d failures", count(never, Failed))
	}
	if count(always, Failed) != 500 {
		t.Errorf("rate 1 must always fail, got %d successes", count(always, Succeeded))
	}
}

// TestSeededOutcomeIsRoughlyFair: at 0.5 about half fail. With a fixed seed the
// answer is always the same, so this can never be flaky. The window (4500 to 5500
// out of 10000) is about ten times wider than chance alone would need.
func TestSeededOutcomeIsRoughlyFair(t *testing.T) {
	failed := count(outcomesOf(SeededOutcome(0.5, 7), 10000), Failed)

	if failed < 4500 || failed > 5500 {
		t.Errorf("a fair coin should fail about 5000 times in 10000, got %d", failed)
	}
}

// TestSeededOutcomeFollowsTheFailRate: at 0.2 about a fifth fail.
func TestSeededOutcomeFollowsTheFailRate(t *testing.T) {
	failed := count(outcomesOf(SeededOutcome(0.2, 7), 10000), Failed)

	if failed < 1700 || failed > 2300 {
		t.Errorf("a rate of 0.2 should fail about 2000 times in 10000, got %d", failed)
	}
}

// TestRandomOutcomeRateZeroAndOne: even with real randomness, the two extremes are
// exact (the coin is always from 0 up to, but not including, 1).
func TestRandomOutcomeRateZeroAndOne(t *testing.T) {
	never := outcomesOf(RandomOutcome(0), 500)
	always := outcomesOf(RandomOutcome(1), 500)

	if count(never, Succeeded) != 500 {
		t.Errorf("rate 0 must always succeed, got %d failures", count(never, Failed))
	}
	if count(always, Failed) != 500 {
		t.Errorf("rate 1 must always fail, got %d successes", count(always, Succeeded))
	}
}

// TestRandomOutcomeGivesBothEndings: a fair coin gives both endings. Over 2000 tosses
// the chance of seeing only one is about one in 10^600, so this is not flaky.
func TestRandomOutcomeGivesBothEndings(t *testing.T) {
	got := outcomesOf(RandomOutcome(0.5), 2000)

	if count(got, Succeeded) == 0 || count(got, Failed) == 0 {
		t.Errorf("a fair coin must give both endings, got %d succeeded and %d failed",
			count(got, Succeeded), count(got, Failed))
	}
}

// ---------------------------------------------------------------------------
// Sequence: the fixed list for tests
// ---------------------------------------------------------------------------

// TestSequenceGivesTheListInOrderAndStartsOver: S, F, then the list starts again.
func TestSequenceGivesTheListInOrderAndStartsOver(t *testing.T) {
	decide := Sequence(Succeeded, Failed)

	got := outcomesOf(decide, 5)

	want := []string{Succeeded, Failed, Succeeded, Failed, Succeeded}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("expected %v, got %v", want, got)
	}
}

// TestSequenceOfOneNeverChanges: Sequence(Failed) means "always Failed".
func TestSequenceOfOneNeverChanges(t *testing.T) {
	got := outcomesOf(Sequence(Failed), 5)

	if count(got, Failed) != 5 {
		t.Errorf("expected Failed five times, got %v", got)
	}
}

// TestSequencesDoNotShareTheirPlace: each Sequence remembers its own position.
// Using one must not move the other.
func TestSequencesDoNotShareTheirPlace(t *testing.T) {
	first := Sequence(Succeeded, Failed)
	second := Sequence(Succeeded, Failed)

	first() // first is now on its second ending
	first()
	got := second() // second has not been used yet

	if got != Succeeded {
		t.Errorf("the second sequence must start from its own beginning, got %s", got)
	}
}

// TestSequencePanicsWithoutAnyEnding: an empty list is a mistake in the code that
// calls it, so it stops at once, with a clear message, when the sequence is built
// (not later, in the middle of a run).
func TestSequencePanicsWithoutAnyEnding(t *testing.T) {
	defer func() {
		got := recover()
		want := "runner.Sequence needs at least one outcome"
		if got != want {
			t.Errorf("expected the panic %q, got %v", want, got)
		}
	}()

	Sequence()

	t.Error("Sequence with no outcomes must panic")
}
