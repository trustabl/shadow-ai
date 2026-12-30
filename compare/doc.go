// Package compare works out which agents are new, gone or changed between two
// runs. It reads no file and asks no source: it takes what a run saw and what the
// runs before it saw.
//
// One rule decides everything. An agent, a platform that lists it, its owner and
// each thing it reaches are facts, and every fact is kept with the sources that
// said it and the places they read. A fact is no more when every source that said
// it read the same places again, in full and in one run, and no longer says it. A
// fact is news when a source that says it now had read that place before. Whatever
// falls between the two is counted with its reason, and never guessed.
package compare
