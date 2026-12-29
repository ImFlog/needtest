package lang

import "sort"

// Recording is which tests run which functions, as seen by running them.
type Recording struct {
	// Tests holds the recorded tests; the other fields refer to them by index.
	Tests []Test `json:"tests"`
	// Functions holds every function seen in the binaries, under the names
	// FunctionKeys gives. No test: none ran it.
	Functions map[string][]int `json:"functions"`
	// Unknown lists the tests that could not be recorded: they failed, or took
	// too long.
	Unknown []int `json:"unknown,omitempty"`
}

// Collector is an adapter that can record its tests.
type Collector interface {
	Adapter
	// Collect runs these tests, jobs at a time, and records them. dir is the
	// root of the project.
	Collect(dir, meta string, tests []Test, jobs int, progress func(done int)) (*Recording, error)
	// FunctionKeys returns the names a recording can hold for a symbol, none
	// when it is no function: the references are followed instead.
	FunctionKeys(s *Symbol) []string
}

// Ran returns the tests that ran a function, and whether the recording knows it.
func (r *Recording) Ran(keys []string) (tests []Test, known bool) {
	for _, k := range keys {
		ids, ok := r.Functions[k]
		known = known || ok
		for _, id := range ids {
			tests = append(tests, r.Tests[id])
		}
	}
	return tests, known
}

// Merge completes a recording of some tests, fresh, with what r says of the
// others. tests are those that exist now, and live tells whether the code
// still has a function: one that comes back later is new code.
func (r *Recording) Merge(fresh *Recording, tests []Test, live func(key string) bool) *Recording {
	out := &Recording{Tests: tests, Functions: map[string][]int{}}
	at := map[Test]int{}
	for i, t := range tests {
		at[t] = i
	}
	again := map[Test]bool{}
	for _, t := range fresh.Tests {
		again[t] = true
	}
	add := func(from *Recording, keep func(Test) bool) {
		ids := func(old []int) []int {
			now := []int{}
			for _, id := range old {
				if i, ok := at[from.Tests[id]]; ok && keep(from.Tests[id]) {
					now = append(now, i)
				}
			}
			return now
		}
		for f, old := range from.Functions {
			if live(f) {
				out.Functions[f] = append(out.Functions[f], ids(old)...)
			}
		}
		out.Unknown = append(out.Unknown, ids(from.Unknown)...)
	}
	add(r, func(t Test) bool { return !again[t] })
	add(fresh, func(Test) bool { return true })
	for f := range out.Functions {
		if out.Functions[f] == nil {
			out.Functions[f] = []int{}
		}
		sort.Ints(out.Functions[f])
	}
	sort.Ints(out.Unknown)
	return out
}
