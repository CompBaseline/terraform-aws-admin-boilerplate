package main

import (
	"encoding/json"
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
		"Z" + strings.Repeat("A1", 6):          valueResource,
		"d-0123456789":                         valueResource,
		"ssoins-0123456789abcdef":              valueResource,
		"p-abcdwxyz":                           valueResource,
		strings.Repeat("0a", 16):               valueResource,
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
		"AROA" + strings.Repeat("A", 15), "Z" + strings.Repeat("A", 11), "Z" + strings.Repeat("A", 32), "vpc-0123abc",
		strings.Repeat("0a", 15) + "0", strings.Repeat("0a", 16) + "0", "p-abcd123",
	} {
		t.Run("ふつうの字面 "+in+" は通す", func(t *testing.T) {
			t.Parallel()
			var p problems
			checkValue(&p, "場所", in)
			assert.Empty(t, p)
		})
	}
}

func Test_checkRules(t *testing.T) {
	t.Parallel()

	t.Run("渡した規則だけを見る", func(t *testing.T) {
		t.Parallel()
		var p problems
		checkRules(&p, forbiddenSource, "場所", "a@example.com <b>")
		assert.Equal(t, problems{valueMarkup + ": 場所 の中にあります"}, p)
	})
}

func Test_checkValues(t *testing.T) {
	t.Parallel()

	account := strings.Repeat("9", 12)
	for name, c := range map[string]struct {
		in     element
		commit string
		want   int
	}{
		"文字":                     {tag("p", words("a@b.c")), "", 2},
		"属性":                     {tag("p").with("aria-label", account), "", 1},
		"要素に分けた値":                {tag("p", tag("b", words(account[:4])), tag("b", words(account[4:]))), "", 1},
		"画像の base64 の中は見ない":      {tag("image").with("href", account), "", 0},
		"画像のほかの属性は見る":            {tag("image").with("width", account+"px"), "", 1},
		"commit の前後の数字をつながない":    {tag("p", words(account[:6]), tag("code", words(sampleCommit)), words(account[6:])), sampleCommit, 0},
		"リンクの先は見る":               {tag("a").with("href", account), "", 1},
		"公開の commit は除く":         {tag("code", words(sampleCommit)), sampleCommit, 0},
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
	t.Run("禁じる値が無ければ通る", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, checkMaterial("a", []byte(`{"a": ["b", 1, null, true]}`)))
	})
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

	for name, value := range map[string]string{
		"外の URL": "https://example.com/x.png", "scheme の無い URL": "//example.com/x", "番地が IPv6": "//[2001:db8::1]/x", "省いた番地": "//[::1]/x", "版の付いた番地": "//[v1.example]/x", "javascript": "javascript:x()",
		"data URI": "data:image/png;base64,AA", "CSS の url": "url(x)", "script": "<script></script>", "閉じる要素": "</text>", "実体の宣言": "<!ENTITY x>",
	} {
		t.Run(name+" が在れば落ちる", func(t *testing.T) {
			t.Parallel()
			raw, err := json.Marshal(map[string]string{"label": value})
			require.NoError(t, err)
			require.ErrorIs(t, checkMaterial("a", raw), errValue)
		})
	}

	t.Run("ふつうの字面の < と / は通す", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, checkMaterial("a", []byte(`{"a < b": "KMS / S3", "c": "10.0.0.0/16", "metadata": "x", "d": "Path syntax: //["}`)))
	})

	for _, raw := range []string{"null", "{}", "[]", "[true]"} {
		t.Run("確かめる値の無い "+raw+" なら落ちる", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, checkMaterial("a", []byte(raw)), errInput)
		})
	}

	t.Run("JSON でなければ落ちる", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, checkMaterial("a", []byte(`{"a": `)), errInput)
		require.ErrorIs(t, checkMaterial("a", []byte(`graph`)), errInput)
	})
}
