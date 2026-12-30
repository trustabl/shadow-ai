package parts

import (
	"reflect"
	"testing"
)

func TestSplitTools(t *testing.T) {
	got, shell := splitTools("Read Bash(git push *), Grep", isShellAny)
	if want := []string{"Bash", "Grep", "Read"}; !reflect.DeepEqual(got, want) || shell {
		t.Fatalf("got %v %v", got, shell)
	}
	if _, shell := splitTools("Bash(*)", isShellAny); !shell {
		t.Fatal("Bash(*) must set shell-shell")
	}
	if _, shell := splitTools("Bash(git *)", isShellAny); shell {
		t.Fatal("Bash(git *) must not")
	}
	got, shell = splitTools([]any{"Read", " Bash ", "Read", 3}, isShellAny)
	if want := []string{"Bash", "Read"}; !reflect.DeepEqual(got, want) || !shell {
		t.Fatalf("list: %v %v", got, shell)
	}
}
