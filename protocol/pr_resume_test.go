package protocol

import (
	"strings"
	"testing"
)

func TestNormalizePullRequestURL(t *testing.T) {
	for _, test := range []struct {
		input string
		want  string
	}{
		{
			input: "https://github.com/Case-Owner/CaSe_REPO/pull/93",
			want:  "https://github.com/case-owner/case_repo/pull/93",
		},
		{
			input: "https://github.com/OWNER/.GitHub/pull/1",
			want:  "https://github.com/owner/.github/pull/1",
		},
		{
			input: "https://github.com/Case-Owner/CaSe_REPO/pull/93/changes",
			want:  "https://github.com/case-owner/case_repo/pull/93",
		},
	} {
		got, err := NormalizePullRequestURL(test.input)
		if err != nil || got != test.want {
			t.Errorf("NormalizePullRequestURL(%q) = %q, %v; want %q", test.input, got, err, test.want)
		}
	}
}

func TestNormalizePullRequestURLRejectsExtraSyntax(t *testing.T) {
	for _, input := range []string{
		"http://github.com/owner/repo/pull/1",
		"https://github.com.evil.test/owner/repo/pull/1",
		"https://github.com@evil.test/owner/repo/pull/1",
		"https://user@github.com/owner/repo/pull/1",
		"https://github.com:443/owner/repo/pull/1",
		"https://github.com/owner/repo/issues/1",
		"https://github.com/owner/repo/discussions/1",
		"https://github.com/owner/../pull/1",
		"https://github.com/own%65r/repo/pull/1",
		"https://github.com/owner/repo/pull/1/",
		"https://github.com/owner/repo/pull/1/files",
		"https://github.com/owner/repo/pull/1/changes/",
		"https://github.com/owner/repo/pull/1/changes?diff=split",
		"https://github.com/owner/repo/pull/1/changes#diff-anchor",
		"https://github.com/owner/repo/pull/1?",
		"https://github.com/owner/repo/pull/1#comment",
		"https://github.com/owner/repo/pull/01",
		"https://github.com/owner/repo/pull/0",
		"https://github.com/owner/repo/pull/-4",
		"https://github.com/owner/repo/pull/18446744073709551616",
		" https://github.com/owner/repo/pull/1",
		"https://github.com/owner/repo/pull/1\n",
		"https://github.com/owner/" + strings.Repeat("r", 101) + "/pull/1",
	} {
		if got, err := NormalizePullRequestURL(input); got != "" || err == nil {
			t.Errorf("NormalizePullRequestURL(%q) = %q, %v; want rejection", input, got, err)
		}
	}
}
