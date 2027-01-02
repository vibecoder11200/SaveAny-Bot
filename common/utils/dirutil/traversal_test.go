package dirutil

import (
	"errors"
	"testing"
)

func TestContainsTraversal(t *testing.T) {
	cases := map[string]bool{
		"..":               true,
		"a/..":             true,
		"../a":             true,
		"a/../b":           true,
		`a\..\b`:           true,
		`..\a`:             true,
		"a/b/..":           true,
		"a//../b":          true,
		"":                 false,
		".":                false,
		"a/b":              false,
		"..foo":            false,
		"foo..":            false,
		"a/.../b":          false,
		"a/b..c/d":         false,
		"a/..b/c":          false,
		"albums/2026/../x": true,
	}
	for input, want := range cases {
		if got := ContainsTraversal(input); got != want {
			t.Errorf("ContainsTraversal(%q) = %v, want %v", input, got, want)
		}
	}
}

func TestValidateUserRelPath(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		wantErr error
	}{
		{name: "empty is root", input: ""},
		{name: "relative", input: "albums/2026"},
		{name: "traversal", input: "albums/../etc", wantErr: ErrRelDirPathTraversal},
		{name: "windows traversal", input: `albums\..\etc`, wantErr: ErrRelDirPathTraversal},
		{name: "absolute", input: "/etc", wantErr: ErrRelDirPathAbsolute},
		{name: "windows absolute", input: `C:\data`, wantErr: ErrRelDirPathAbsolute},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateUserRelPath(tc.input)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("ValidateUserRelPath(%q) = %v, want nil", tc.input, err)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("ValidateUserRelPath(%q) = %v, want %v", tc.input, err, tc.wantErr)
			}
		})
	}
}
