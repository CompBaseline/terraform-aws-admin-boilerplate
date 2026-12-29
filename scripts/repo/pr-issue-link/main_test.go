package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	repo      = "o/r"
	issueURL  = "https://github.com/o/r/issues/1"
	prURL     = "https://github.com/o/r/pull/2"
	issueJSON = `{"id":"ISSUE","url":"` + issueURL + `"}`
	prJSON    = `{"data":{"repository":{"pullRequest":{"id":"PR","url":"` + prURL + `","closingIssuesReferences":{"nodes":`
	prEnd     = `}}}}}`
	issueData = `{"data":{"repository":{"issue":` + issueJSON + `}}}`
)

func Test_run(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, before, after, wantErr string
		writes                       int
	}{
		{"追加後に再照合", "[]", "[" + issueJSON + "]", "", 1},
		{"既に紐付け済み", "[" + issueJSON + "]", "", "", 0},
		{"上限に達した", "[" + strings.Repeat(`{"url":"other"},`, 9) + `{"url":"other"}]`, "", "上限", 0},
		{"追加後の応答で確認できない", "[]", "[]", "照合できません", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			writes := 0
			invoke := func(_ []byte, step string) ([]byte, error) {
				switch step {
				case "origin":
					return []byte("git@github.com:o/r.git\n"), nil
				case "pr":
					if writes > 0 {
						return []byte(prJSON + tc.after + prEnd), nil
					}
					return []byte(prJSON + tc.before + prEnd), nil
				case "issue":
					return []byte(issueData), nil
				case "link":
					writes++
					return nil, nil
				default:
					t.Fatalf("未定義の操作 %s", step)
					return nil, nil
				}
			}
			var out bytes.Buffer
			err := run([]string{"2", "1"}, &out, invoke)
			assert.Equal(t, tc.writes, writes)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				assert.Empty(t, out.String())
			} else {
				require.NoError(t, err)
				assert.Equal(t, prURL+" → "+issueURL+"\n", out.String())
			}
		})
	}
	require.Error(t, run([]string{"--help", "1"}, io.Discard, nil))
	require.Error(t, run([]string{"2", "1"}, io.Discard, func([]byte, string) ([]byte, error) {
		return []byte("https://example.org/o/r"), nil
	}))
}

func Test_positiveNumber(t *testing.T) {
	t.Parallel()
	assert.True(t, positiveNumber("2760"))
	for _, s := range []string{"", "0", "-1", "01", "+1", "2\n", "--help"} {
		assert.False(t, positiveNumber(s), s)
	}
}

func Test_ensureLink(t *testing.T) {
	t.Parallel()
	failed := errors.New("read failed")
	invoke := func(_ []byte, step string) ([]byte, error) {
		if step == "pr" {
			return nil, failed
		}
		assert.Equal(t, "link", step)
		return nil, nil
	}
	err := ensureLink(invoke, repo, "2", pullRequest{}, reference{URL: issueURL})
	require.ErrorIs(t, err, failed)
}

func Test_readPR(t *testing.T) {
	t.Parallel()
	pr, err := readPR(reply(prJSON+"[]"+prEnd), repo, "2")
	require.NoError(t, err)
	assert.Equal(t, "PR", pr.ID)
	for _, body := range []string{"{}", "invalid", prJSON + "null" + prEnd} {
		_, err := readPR(reply(body), repo, "2")
		require.Error(t, err)
	}
}

func Test_readIssue(t *testing.T) {
	t.Parallel()
	issue, err := readIssue(reply(issueData), repo, "1")
	require.NoError(t, err)
	assert.Equal(t, "ISSUE", issue.ID)
	_, err = readIssue(reply("{}"), repo, "1")
	require.Error(t, err)
}

func Test_readReference(t *testing.T) {
	t.Parallel()
	data, err := readReference(func(input []byte, step string) ([]byte, error) {
		assert.Equal(t, "issue", step)
		assert.JSONEq(t, `{"query":"test","variables":{"owner":"o","repo":"r","number":1}}`, string(input))
		return []byte(issueData), nil
	}, "issue", "test", repo, "1")
	require.NoError(t, err)
	assert.Equal(t, issueData, string(data))
}

func Test_linked(t *testing.T) {
	t.Parallel()
	issue := reference{URL: issueURL}
	assert.False(t, linked(pullRequest{}, issue))
	var pr pullRequest
	pr.ClosingIssues.Nodes = []reference{issue}
	assert.True(t, linked(pr, issue))
}

func Test_addLink(t *testing.T) {
	t.Parallel()
	failure := errors.New("GitHub error")
	err := addLink(func(input []byte, step string) ([]byte, error) {
		assert.Equal(t, "link", step)
		var body struct {
			Query     string
			Variables map[string]string
		}
		require.NoError(t, json.Unmarshal(input, &body))
		assert.Equal(t, linkIssue, body.Query)
		assert.Equal(t, map[string]string{"pr": "PR", "issue": "ISSUE"}, body.Variables)
		return nil, failure
	}, "PR", "ISSUE")
	require.ErrorIs(t, err, failure)
}

func Test_call(t *testing.T) {
	t.Parallel()
	_, err := call(nil, "unknown")
	require.Error(t, err)
}

func Test_main(t *testing.T) {
	t.Skip("プロセス終了を行う入口。判定と外部操作の組み立ては同じパッケージで検査する")
}

func reply(body string) invoke {
	return func([]byte, string) ([]byte, error) { return []byte(body), nil }
}
