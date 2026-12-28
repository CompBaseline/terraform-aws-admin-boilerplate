package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_checkValue(t *testing.T) {
	t.Parallel()

	account := strings.Repeat("9", 12)
	for in, want := range map[string]string{
		"id " + account + "x":                  valueAccount,
		"arn:aws-cn:iam::x":                    valueARN,
		"ARN:aws:s3:::b":                       valueARN,
		"x a.b+c@example.co.jp":                valueMail,
		"(sg-0123abcd)":                        valueResource,
		"subnet-0123456789abcdef0":             valueResource,
		"r-ab12":                               valueResource,
		"ou-ab12-abcdefgh":                     valueResource,
		"o-abcdefghij":                         valueResource,
		"ABCDEF01-0000-1111-2222-abcdefabcdef": valueResource,
		"AROA" + strings.Repeat("A", 16):       valueResource,
		"Z" + strings.Repeat("A1", 8):          valueResource,
	} {
		t.Run(in+" を見つけ、その値を出さない", func(t *testing.T) {
			t.Parallel()
			var p problems
			checkValue(&p, "場所", in)
			if assert.Len(t, p, 1) {
				assert.Equal(t, want+": 場所 の中にあります", p[0])
			}
		})
	}

	for _, in := range []string{
		"", strings.Repeat("9", 11), "us-east-1", "log-archive", "break-glass", "ops-notification", "10.0.0.0/16", "ADR-0606",
		"private-aws-access", "#0b62c4", "@media", "2020-05-25T17:43:52", "aws_kms_key", "GuardDuty",
	} {
		t.Run("ふつうの字面 "+in+" は通す", func(t *testing.T) {
			t.Parallel()
			var p problems
			checkValue(&p, "場所", in)
			assert.Empty(t, p)
		})
	}
}

func Test_checkValues(t *testing.T) {
	t.Parallel()

	account := strings.Repeat("9", 12)
	for name, c := range map[string]struct {
		in     element
		commit string
		want   int
	}{
		"文字":                {tag("p", words("a@b.c")), "", 2},
		"属性":                {tag("p").with("aria-label", account), "", 1},
		"要素に分けた値":           {tag("p", tag("b", words(account[:4])), tag("b", words(account[4:]))), "", 1},
		"画像の base64 の中は見ない": {tag("image").with("href", account), "", 0},
		"リンクの先は見る":          {tag("a").with("href", account), "", 1},
		"公開の commit は除く":    {tag("code", words(sampleCommit)), sampleCommit, 0},
		"公開しないときは commit の字面も見る": {tag("code", words(sampleCommit)), "", 2},
		"commit に続けた値は除かない":      {tag("code", words(sampleCommit+account)), sampleCommit, 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var p problems
			checkValues(&p, c.in, c.commit)
			assert.Len(t, p, c.want, "%v", p)
		})
	}
}

func Test_checkMaterial(t *testing.T) {
	t.Parallel()

	account := strings.Repeat("9", 12)
	require.NoError(t, checkMaterial("a", []byte(`{"a": ["b", 1, null, true]}`)))
	for name, raw := range map[string]string{
		"キー":     `{"` + account + `": 1}`,
		"値":      `{"a": {"b": ["` + account + `"]}}`,
		"数":      `{"a": ` + account + `}`,
		"逃がした字面": `{"a": "\u0061@example.com"}`,
	} {
		t.Run(name+"に禁じる値が在れば落ちる", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, checkMaterial("a", []byte(raw)), errValue)
		})
	}

	t.Run("JSON でなければ落ちる", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, checkMaterial("a", []byte(`{"a": `)), errInput)
		require.ErrorIs(t, checkMaterial("a", []byte(`graph`)), errInput)
	})
}
