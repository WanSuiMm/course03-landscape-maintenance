package main

import "testing"

func TestParseArgs(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want options
		bad  bool
	}{
		{name: "continuous relay", args: []string{"relay"}, want: options{mode: relayMode}},
		{name: "one analytics batch", args: []string{"analytics", "--once"}, want: options{mode: analyticsMode, once: true}},
		{name: "reject unknown worker", args: []string{"projector"}, bad: true},
		{name: "reject unknown flag", args: []string{"relay", "--wat"}, bad: true},
		{name: "reject positional tail", args: []string{"relay", "extra"}, bad: true},
		{name: "require worker", bad: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseArgs(test.args)
			if (err != nil) != test.bad {
				t.Fatalf("parseArgs(%v) error = %v, want error %t", test.args, err, test.bad)
			}
			if err == nil && got != test.want {
				t.Fatalf("parseArgs(%v) = %#v, want %#v", test.args, got, test.want)
			}
		})
	}
}
