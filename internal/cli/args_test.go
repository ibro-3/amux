package cli

import (
	"flag"
	"testing"
)

func TestReorderArgs(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	name := fs.String("name", "", "")
	merge := fs.Bool("merge", false, "")
	args := reorderArgs(fs, []string{"docs", "--name", "x", "--merge", "extra"})
	if err := fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	if *name != "x" || !*merge {
		t.Fatalf("flags not parsed: name=%q merge=%v", *name, *merge)
	}
	if fs.NArg() != 2 || fs.Arg(0) != "docs" || fs.Arg(1) != "extra" {
		t.Fatalf("positionals = %v, want [docs extra]", fs.Args())
	}
}

func TestReorderArgsTerminator(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	fs.String("name", "", "")
	args := reorderArgs(fs, []string{"a", "--", "--name", "b"})
	if err := fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	if fs.NArg() != 3 || fs.Arg(0) != "a" || fs.Arg(1) != "--name" || fs.Arg(2) != "b" {
		t.Fatalf("positionals = %v, want [a --name b]", fs.Args())
	}
}
