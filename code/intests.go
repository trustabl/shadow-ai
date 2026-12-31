package code

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// testFolders hold a repo's tests and what they use. They are the folders the Analyzer
// takes for tests, which keeps their findings out of its score. A folder of examples is
// not one: a team can run what is in it.
var testFolders = map[string]bool{
	"test": true, "tests": true, "testing": true, "testdata": true, "e2e": true, "fixtures": true, "mocks": true,
	"__tests__": true, "__mocks__": true, "__fixtures__": true,
}

// testSource matches the name of a file that holds tests, by the custom of its
// language, as the Analyzer does. It is narrower than testFile: an agent in test.py may
// well be one that somebody runs, and leaving it out would hide it. For the same reason
// it minds the case where the Analyzer does not: Latest.cs is no test.
var testSource = regexp.MustCompile(`^(?:(?i:conftest\.py|tests\.py|test_.*|.*_test\.(?:py|go)|.*\.(?:test|spec)\.[cm]?[jt]sx?)|.*Tests?\.cs|.*Test\.php)$`)

// inTests reports whether a path in a repo, with forward slashes, is test code by its
// shape alone.
func inTests(rel string) bool {
	if !plainRepoPath(rel) {
		return false
	}
	folders := strings.Split(strings.ToLower(path.Dir(rel)), "/")
	return slices.ContainsFunc(folders, func(f string) bool { return testFolders[f] }) || testSource.MatchString(path.Base(rel))
}
