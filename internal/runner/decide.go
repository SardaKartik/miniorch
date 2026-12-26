package runner

import "math/rand/v2"

// fromCoin builds a decide function out of a coin and a fail rate.
//
// The coin gives a number from 0 up to (but not including) 1. If that number is
// LESS than failRate the job failed, otherwise it succeeded:
//
//	failRate 0.5: a coin of 0.2 -> Failed, a coin of 0.8 -> Succeeded
//	failRate 0:   never less than 0, so every job succeeds
//	failRate 1:   always less than 1, so every job fails
//
// failRate should be between 0 and 1. The agent checks that when it reads its
// flags; outside that range the function does not break, it just always succeeds
// (below 0) or always fails (above 1).
func fromCoin(failRate float64, coin func() float64) func() string {
	return func() string {
		if coin() < failRate {
			return Failed
		}
		return Succeeded
	}
}

// RandomOutcome returns a decide function with real randomness: every run of the
// program gives a different series of endings. failRate is the chance that a job
// fails (0.5 is a fair coin).
func RandomOutcome(failRate float64) func() string {
	return fromCoin(failRate, rand.Float64)
}

// SeededOutcome is RandomOutcome, but repeatable: the same seed always gives the
// same series of endings. Use it to replay a run that went wrong.
//
// The returned function is for ONE caller at a time (the agent's loop). It is not
// safe to call from several goroutines at once.
func SeededOutcome(failRate float64, seed uint64) func() string {
	generator := rand.New(rand.NewPCG(seed, seed))
	return fromCoin(failRate, generator.Float64)
}

// Sequence returns a decide function that gives the listed endings in order, and
// when the list runs out it starts again from the first. It is for tests: the
// endings are exactly what you wrote, every time.
//
//	decide := Sequence(Succeeded, Failed)
//	decide() // Succeeded
//	decide() // Failed
//	decide() // Succeeded again (the list started over)
//
// Sequence(Failed) on its own means "always Failed".
func Sequence(outcomes ...string) func() string {
	// An empty list could not give any ending. That is a mistake in the code that
	// calls us, so we stop right away with a clear message.
	if len(outcomes) == 0 {
		panic("runner.Sequence needs at least one outcome")
	}

	// next counts how many endings have been given. The returned function carries
	// it along and remembers it between calls.
	next := 0
	return func() string {
		// next % len wraps around: with 2 outcomes it goes 0, 1, 0, 1, ...
		outcome := outcomes[next%len(outcomes)]
		next++
		return outcome
	}
}
