// Package state holds what the tool keeps between runs: a stable id and a
// first seen time for every agent and device, so an agent keeps its id when a
// source is added or removed. What each source saw, for the next run to compare
// with, is in a file of its own.
//
// The state lives in one folder. A run holds a lock on a file in it, so two
// runs never write at once. The folder the package makes, and every file it
// writes, can be read by its owner only: mode 0700 and 0600 on Unix, an access
// list with one entry for the user on Windows. A folder that already exists
// keeps its permissions, and on Unix one that group or others can write to is
// refused.
package state
