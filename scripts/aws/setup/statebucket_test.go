package main

import (
	"bytes"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	sbAccount  = "1111" + "1111" + "1111"
	sbName     = "tabp-admin-tfstate-" + sbAccount + "-" + testRegion + "-an"
	sbTarget   = " --bucket " + sbName + " --expected-bucket-owner " + sbAccount
	sbCreate   = "s3api create-bucket --bucket " + sbName + " --bucket-namespace account-regional --object-ownership BucketOwnerEnforced --create-bucket-configuration LocationConstraint=" + testRegion
	sbBlock    = "s3api put-public-access-block" + sbTarget + " --public-access-block-configuration BlockPublicAcls=true,IgnorePublicAcls=true,BlockPublicPolicy=true,RestrictPublicBuckets=true"
	sbVersion  = "s3api put-bucket-versioning" + sbTarget + " --versioning-configuration Status=Enabled"
	sbContents = "s3api list-object-versions" + sbTarget + " --max-keys 1 --no-paginate"
	sbInput    = "tabp\n"
)

// hookReader は、読まれる直前に hook を呼ぶ。人が入力している間の変化を表す。
type hookReader struct {
	hook func()
	in   io.Reader
}

func (h hookReader) Read(p []byte) (int, error) {
	h.hook()

	return h.in.Read(p)
}

type sbState int

const (
	sbAbsent sbState = iota
	sbCreated
	sbBlocked
	sbDone
)

func s3Error(t *testing.T, code string) awsResult {
	t.Helper()

	return fail(t, "An error occurred ("+code+") when calling the X operation: x")
}

func stateBucketReads(t *testing.T, state sbState) map[string]awsResult {
	t.Helper()

	m := map[string]awsResult{
		"s3api get-bucket-versioning" + sbTarget:              ok(""),
		"s3api get-public-access-block" + sbTarget:            s3Error(t, "NoSuchPublicAccessBlockConfiguration"),
		"s3api get-bucket-policy" + sbTarget:                  s3Error(t, "NoSuchBucketPolicy"),
		"s3api get-bucket-tagging" + sbTarget:                 s3Error(t, "NoSuchTagSet"),
		"s3api get-bucket-lifecycle-configuration" + sbTarget: s3Error(t, "NoSuchLifecycleConfiguration"),
		"s3api get-object-lock-configuration" + sbTarget:      s3Error(t, "ObjectLockConfigurationNotFoundError"),
		"s3api get-bucket-ownership-controls" + sbTarget:      ok(`{"OwnershipControls":{"Rules":[{"ObjectOwnership":"BucketOwnerEnforced"}]}}`),
		"s3api get-bucket-encryption" + sbTarget:              ok(`{"ServerSideEncryptionConfiguration":{"Rules":[{"ApplyServerSideEncryptionByDefault":{"SSEAlgorithm":"AES256"},"BlockedEncryptionTypes":{"EncryptionType":["SSE-C"]}}]}}`),
		sbContents:                                            ok(""),
	}

	if state == sbAbsent {
		m["s3api get-bucket-versioning"+sbTarget] = s3Error(t, noSuchBucketCode)
	}

	if state >= sbBlocked {
		m["s3api get-public-access-block"+sbTarget] = ok(`{"PublicAccessBlockConfiguration":{"BlockPublicAcls":true,"IgnorePublicAcls":true,"BlockPublicPolicy":true,"RestrictPublicBuckets":true}}`)
	}

	if state == sbDone {
		m["s3api get-bucket-versioning"+sbTarget] = ok(`{"Status":"Enabled"}`)
	}

	return m
}

func stateBucketWorld(t *testing.T, state sbState) *fakeAWS {
	t.Helper()

	m := stateBucketReads(t, state)
	maps.Copy(m, map[string]awsResult{"sts get-caller-identity": ok(callerUser), describeOrg: noOrg(t, "DescribeOrganization"), sbCreate: ok(`{}`), sbBlock: ok(""), sbVersion: ok("")})

	f := newFakeAWS(t, m)
	f.onWrite(sbCreate, stateBucketReads(t, sbCreated))
	f.onWrite(sbBlock, stateBucketReads(t, sbBlocked))
	f.onWrite(sbVersion, stateBucketReads(t, sbDone))

	return f
}

func runStateBucket(t *testing.T, f *fakeAWS, account, input string) (string, error) {
	t.Helper()

	term, out := tty(input)
	term.hidden = hiddenLines(account)
	err := createStateBucket(testOptionsUC(nil), testClient(f, stateBucketWrites...), term)

	return out.String(), err
}

func Test_createStateBucket(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		state sbState
		want  []string
	}{
		"無ければ3つを順に書く":                          {sbAbsent, []string{sbCreate, sbBlock, sbVersion}},
		"作った直後で止まっていれば残りの2つを書く":                {sbCreated, []string{sbBlock, sbVersion}},
		"Public Access Block まで済んでいれば版管理だけを書く": {sbBlocked, []string{sbVersion}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := stateBucketWorld(t, tc.state)
			out, err := runStateBucket(t, f, sbAccount, sbInput)
			require.NoError(t, err)
			assert.Equal(t, tc.want, f.writes())
			assert.Equal(t, tc.state != sbAbsent, strings.Contains(out, "自分の作りかけでなければ"))

			plan, _, _ := strings.Cut(out, "✅")
			assert.Contains(t, plan, sbName+"（region "+testRegion+"）")

			for line, write := range map[string]string{"+ Bucket（": sbCreate, "+ Public Access Block": sbBlock, "+ 版管理を Enabled": sbVersion} {
				assert.Equal(t, slices.Contains(tc.want, write), strings.Contains(plan, line), line)
			}
		})
	}

	const blockOn = `{"PublicAccessBlockConfiguration":{"BlockPublicAcls":true,"IgnorePublicAcls":true,"BlockPublicPolicy":true,"RestrictPublicBuckets":true}}`

	for _, item := range []string{"BlockPublicAcls", "IgnorePublicAcls", "BlockPublicPolicy", "RestrictPublicBuckets"} {
		t.Run("版管理が済み、"+item+" だけが false なら、Public Access Block だけを書く", func(t *testing.T) {
			t.Parallel()

			f := stateBucketWorld(t, sbDone)
			f.responses["s3api get-public-access-block"+sbTarget] = ok(strings.Replace(blockOn, `"`+item+`":true`, `"`+item+`":false`, 1))
			f.onWrite(sbBlock, stateBucketReads(t, sbDone))
			_, err := runStateBucket(t, f, sbAccount, sbInput)
			require.NoError(t, err)
			assert.Equal(t, []string{sbBlock}, f.writes())
		})
	}

	t.Run("端末でなければ errNotTerminal で書かない", func(t *testing.T) {
		t.Parallel()

		f := stateBucketWorld(t, sbAbsent)
		term := newTerminal(strings.NewReader(sbInput), &bytes.Buffer{}, false)
		term.hidden = hiddenLines(sbAccount)
		require.ErrorIs(t, createStateBucket(testOptionsUC(nil), testClient(f, stateBucketWrites...), term), errNotTerminal)
		assert.Empty(t, f.writes())
	})

	t.Run("済んでいれば、入力を求めずに書かない", func(t *testing.T) {
		t.Parallel()

		f := stateBucketWorld(t, sbDone)
		out, err := runStateBucket(t, f, "", "")
		require.NoError(t, err)
		assert.Empty(t, f.writes())
		assert.Contains(t, out, "既に段1 の形")
	})

	for name, tc := range map[string]struct {
		account, input string
		want           error
	}{
		"アカウントの ID が違えば errAccountMismatch": {ec2Member, sbInput, errAccountMismatch},
		"project の名前が違えば errNotConfirmed":   {sbAccount, "x\n", errNotConfirmed},
	} {
		t.Run(name+"、書かない", func(t *testing.T) {
			t.Parallel()

			f := stateBucketWorld(t, sbAbsent)
			_, err := runStateBucket(t, f, tc.account, tc.input)
			require.ErrorIs(t, err, tc.want)
			assert.Empty(t, f.writes())
		})
	}

	for name, tc := range map[string]struct {
		call string
		resp string
		line string
	}{
		"Bucket Policy が在れば": {"get-bucket-policy" + sbTarget, `{"Policy":"{}"}`, "Bucket Policy が在る"},
		"tag が在れば":           {"get-bucket-tagging" + sbTarget, `{"TagSet":[]}`, "tag が在る"},
		"lifecycle が在れば":     {"get-bucket-lifecycle-configuration" + sbTarget, `{"Rules":[]}`, "lifecycle が在る"},
		"Object Lock が有効なら":  {"get-object-lock-configuration" + sbTarget, `{"ObjectLockConfiguration":{"ObjectLockEnabled":"Enabled"}}`, "Object Lock が有効である"},
		"MFA Delete が有効なら":   {"get-bucket-versioning" + sbTarget, `{"Status":"Enabled","MFADelete":"Enabled"}`, "MFA Delete が有効である"},
		"版管理が Suspended なら":  {"get-bucket-versioning" + sbTarget, `{"Status":"Suspended"}`, "版管理が Suspended"},
		"所有権が違えば":            {"get-bucket-ownership-controls" + sbTarget, `{"OwnershipControls":{"Rules":[{"ObjectOwnership":"ObjectWriter"}]}}`, "所有権が"},
		"所有権の設定が0件なら":        {"get-bucket-ownership-controls" + sbTarget, `{"OwnershipControls":{"Rules":[]}}`, "所有権が"},
		"所有権の設定が2件なら":        {"get-bucket-ownership-controls" + sbTarget, `{"OwnershipControls":{"Rules":[{"ObjectOwnership":"BucketOwnerEnforced"},{"ObjectOwnership":"ObjectWriter"}]}}`, "所有権が"},
		"暗号化の設定が0件なら":        {"get-bucket-encryption" + sbTarget, `{"ServerSideEncryptionConfiguration":{"Rules":[]}}`, "既定の暗号化が"},
		"暗号化の設定が2件なら":        {"get-bucket-encryption" + sbTarget, `{"ServerSideEncryptionConfiguration":{"Rules":[{"ApplyServerSideEncryptionByDefault":{"SSEAlgorithm":"AES256"},"BlockedEncryptionTypes":{"EncryptionType":["SSE-C"]}},{"ApplyServerSideEncryptionByDefault":{"SSEAlgorithm":"aws:kms"}}]}}`, "既定の暗号化が"},
		"SSE-KMS なら":         {"get-bucket-encryption" + sbTarget, `{"ServerSideEncryptionConfiguration":{"Rules":[{"ApplyServerSideEncryptionByDefault":{"SSEAlgorithm":"aws:kms"},"BlockedEncryptionTypes":{"EncryptionType":["SSE-C"]}}]}}`, "既定の暗号化が"},
		"SSE-C を拒んでいなければ":    {"get-bucket-encryption" + sbTarget, `{"ServerSideEncryptionConfiguration":{"Rules":[{"ApplyServerSideEncryptionByDefault":{"SSEAlgorithm":"AES256"}}]}}`, "既定の暗号化が"},
		"object が在れば":        {strings.TrimPrefix(sbContents, "s3api "), `{"Versions":[{"Key":"k"}]}`, "object か版が在る"},
		"削除マーカーだけが在っても":      {strings.TrimPrefix(sbContents, "s3api "), `{"DeleteMarkers":[{"Key":"k"}]}`, "object か版が在る"},
	} {
		t.Run(name+"、段1 の途中と読まずに errPrecondition で書かない", func(t *testing.T) {
			t.Parallel()

			f := stateBucketWorld(t, sbCreated)
			f.responses["s3api "+tc.call] = ok(tc.resp)
			_, err := runStateBucket(t, f, sbAccount, sbInput)
			require.ErrorIs(t, err, errPrecondition)
			require.ErrorContains(t, err, tc.line)
			assert.Empty(t, f.writes())
		})
	}

	for name, tc := range map[string]struct{ call, code, line string }{
		"所有権の設定が無ければ": {"get-bucket-ownership-controls", "OwnershipControlsNotFoundError", "所有権が"},
		"暗号化の設定が無ければ": {"get-bucket-encryption", "ServerSideEncryptionConfigurationNotFoundError", "既定の暗号化が"},
	} {
		t.Run(name+"、errPrecondition で書かない", func(t *testing.T) {
			t.Parallel()

			f := stateBucketWorld(t, sbCreated)
			f.responses["s3api "+tc.call+sbTarget] = s3Error(t, tc.code)
			_, err := runStateBucket(t, f, sbAccount, sbInput)
			require.ErrorIs(t, err, errPrecondition)
			require.ErrorContains(t, err, tc.line)
			assert.Empty(t, f.writes())
		})
	}

	for call := range stateBucketReads(t, sbCreated) {
		for name, tc := range map[string]struct {
			resp awsResult
			want error
		}{
			"権限の不足なら errAWSFailed":              {s3Error(t, "AccessDenied"), errAWSFailed},
			"不在の code に似た code なら errAWSFailed": {s3Error(t, noSuchBucketCode+"Extra"), errAWSFailed},
			"code の無い失敗なら errAWSFailed":         {fail(t, "Could not connect to the endpoint URL: "+noSuchBucketCode), errAWSFailed},
			"JSON でなければ errAWSResponse":         {ok("{"), errAWSResponse},
			"null なら errAWSResponse":            {ok("null"), errAWSResponse},
			"配列なら errAWSResponse":               {ok("[]"), errAWSResponse},
		} {
			t.Run(strings.Fields(call)[1]+" の応答が、"+name+"、書かない", func(t *testing.T) {
				t.Parallel()

				f := stateBucketWorld(t, sbCreated)
				f.responses[call] = tc.resp
				_, err := runStateBucket(t, f, sbAccount, sbInput)
				require.ErrorIs(t, err, tc.want)
				assert.Empty(t, f.writes())
			})
		}
	}

	for name, tc := range map[string]struct {
		resp awsResult
		want error
	}{
		"組織が既に在れば errPrecondition":  {ok(`{"Organization":{"Id":"o-1"}}`), errPrecondition},
		"組織の有無を読めなければ errAWSFailed": {fail(t, "An error occurred (AccessDeniedException) when calling the DescribeOrganization operation: x"), errAWSFailed},
	} {
		t.Run(name+"、書かない", func(t *testing.T) {
			t.Parallel()

			f := stateBucketWorld(t, sbAbsent)
			f.responses[describeOrg] = tc.resp
			_, err := runStateBucket(t, f, sbAccount, sbInput)
			require.ErrorIs(t, err, tc.want)
			assert.Empty(t, f.writes())
		})
	}

	t.Run("アカウントの ID が違えば、ID を含む Bucket の名前を出さない", func(t *testing.T) {
		t.Parallel()

		out, err := runStateBucket(t, stateBucketWorld(t, sbAbsent), ec2Member, sbInput)
		require.ErrorIs(t, err, errAccountMismatch)
		assert.NotContains(t, out, sbAccount)
	})

	t.Run("読んでいる間に Bucket が消えれば、段1 の形と読まずに errAWSResponse", func(t *testing.T) {
		t.Parallel()

		f := stateBucketWorld(t, sbDone)
		f.responses[sbContents] = s3Error(t, noSuchBucketCode)
		out, err := runStateBucket(t, f, sbAccount, sbInput)
		require.ErrorIs(t, err, errAWSResponse)
		assert.NotContains(t, out, "✅")
		assert.Empty(t, f.writes())
	})

	for name, change := range map[string]func(*fakeAWS){
		"Bucket の状態が変われば": func(f *fakeAWS) { f.responses["s3api get-bucket-policy"+sbTarget] = ok(`{"Policy":"{}"}`) },
		"組織ができれば":         func(f *fakeAWS) { f.responses[describeOrg] = ok(`{"Organization":{"Id":"o-1"}}`) },
	} {
		t.Run("project の名前を待つ間に"+name+" errPrecondition で書かない。差分はその前に出ている", func(t *testing.T) {
			t.Parallel()

			var (
				out    bytes.Buffer
				shown  string
				before []string
			)

			f := stateBucketWorld(t, sbCreated)
			term := newTerminal(hookReader{func() {
				shown = out.String()
				before = f.ops()

				change(f)
			}, strings.NewReader(sbInput)}, &out, true)
			term.hidden = hiddenLines(sbAccount)
			require.ErrorIs(t, createStateBucket(testOptionsUC(nil), testClient(f, stateBucketWrites...), term), errPrecondition)
			assert.Empty(t, f.writes())
			assert.Contains(t, shown, "+ Public Access Block")
			assert.Contains(t, shown, "+ 版管理を Enabled")
			assert.Contains(t, before, describeOrg)
		})
	}

	for name, tc := range map[string]struct {
		failed string
		writes int
	}{
		"作成が落ちれば":                   {sbCreate, 1},
		"Public Access Block が落ちれば": {sbBlock, 2},
		"版管理が落ちれば":                  {sbVersion, 3},
	} {
		t.Run(name+"、後を書かず、送り直さない", func(t *testing.T) {
			t.Parallel()

			f := stateBucketWorld(t, sbAbsent)
			f.responses[tc.failed] = fail(t, "Read timeout")
			out, err := runStateBucket(t, f, sbAccount, sbInput)
			require.ErrorIs(t, err, errAWSFailed)
			assert.Len(t, f.writes(), tc.writes)
			assert.NotContains(t, out, "✅")
		})
	}

	t.Run("書いた後も段1 の形にならなければ、済んだと出さない", func(t *testing.T) {
		t.Parallel()

		f := stateBucketWorld(t, sbBlocked)
		f.onWrite(sbVersion, stateBucketReads(t, sbBlocked))
		out, err := runStateBucket(t, f, sbAccount, sbInput)
		require.ErrorIs(t, err, errAWSResponse)
		assert.NotContains(t, out, "✅")
	})

	t.Run("書いている間に object が置かれれば、済んだと出さない", func(t *testing.T) {
		t.Parallel()

		f := stateBucketWorld(t, sbBlocked)
		after := stateBucketReads(t, sbDone)
		after[sbContents] = ok(`{"Versions":[{"Key":"k"}]}`)
		f.onWrite(sbVersion, after)
		out, err := runStateBucket(t, f, sbAccount, sbInput)
		require.ErrorIs(t, err, errAWSResponse)
		assert.NotContains(t, out, "✅")
	})
}

func Test_writeStateBucket(t *testing.T) {
	t.Parallel()

	t.Run("us-east-1 では LocationConstraint を付けない", func(t *testing.T) {
		t.Parallel()

		var got []string

		c := &client{region: usEast1Region, writes: stateBucketWrites, aws: func(args ...string) awsResult {
			got = append(got, strings.Join(args, " "))

			return ok("")
		}}
		require.NoError(t, writeStateBucket(c, "b", sbAccount, stateBucket{}))
		require.Len(t, got, 3)
		assert.NotContains(t, got[0], "LocationConstraint")
	})

	// CLI で作るものと取り込むものは同じ変更で揃える（ADR-0602 決定7）。
	t.Run("env/admin/identity の import block は、この入口が置く Bucket とその3つの設定だけ", func(t *testing.T) {
		t.Parallel()

		src, err := os.ReadFile(filepath.Join("..", "..", "..", "env", "admin", "identity", "imports.tf"))
		require.NoError(t, err)

		// create-bucket は、--object-ownership で所有権の設定も置く。
		addresses := map[string][]string{
			"s3api create-bucket":           {"aws_s3_bucket.this", "aws_s3_bucket_ownership_controls.this"},
			"s3api put-public-access-block": {"aws_s3_bucket_public_access_block.this"},
			"s3api put-bucket-versioning":   {"aws_s3_bucket_versioning.this"},
		}

		var want []string

		for _, w := range stateBucketWrites {
			require.Contains(t, addresses, w)

			for _, a := range addresses[w] {
				want = append(want, "module.state_backend.module.s3."+a+" local.state_bucket_name")
			}
		}

		var got []string
		for _, m := range regexp.MustCompile(`(?m)^import \{\n  to = (\S+)\n  id = (\S+)\n\}$`).FindAllStringSubmatch(string(src), -1) {
			got = append(got, m[1]+" "+m[2])
		}

		assert.Len(t, got, strings.Count(string(src), "import {"))
		assert.ElementsMatch(t, want, got)
	})
}

func Test_stateBucket_done(t *testing.T) {
	t.Parallel()

	full := stateBucket{exists: true, publicBlock: true, versioning: statusEnabled}
	assert.True(t, full.done())

	for name, change := range map[string]func(*stateBucket){
		"Bucket が無い":              func(b *stateBucket) { b.exists = false },
		"Public Access Block が無い": func(b *stateBucket) { b.publicBlock = false },
		"版管理が止まっている":              func(b *stateBucket) { b.versioning = "Suspended" },
		"段1 に無いものが在る":             func(b *stateBucket) { b.foreign = "tag が在る" },
	} {
		t.Run(name+"なら false", func(t *testing.T) {
			t.Parallel()

			b := full
			change(&b)
			assert.False(t, b.done())
		})
	}
}

func Test_optionalS3(t *testing.T) {
	t.Parallel()

	const call = "s3api get-bucket-policy"

	for name, tc := range map[string]struct {
		response awsResult
		found    bool
		policy   string
		want     error
	}{
		"JSON の object なら読む":           {ok(`{"Policy":"p"}`), true, "p", nil},
		"本文が空なら v に触れず true":           {ok("\n"), true, "before", nil},
		"名指した code なら false":           {s3Error(t, "NoSuchBucketPolicy"), false, "before", nil},
		"ほかの code なら errAWSFailed":     {s3Error(t, "AccessDenied"), false, "before", errAWSFailed},
		"null なら errAWSResponse":       {ok("null"), false, "before", errAWSResponse},
		"壊れた object なら errAWSResponse": {ok(`{"Policy":`), false, "before", errAWSResponse},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var v struct {
				Policy string `json:"Policy"`
			}

			v.Policy = "before"

			found, err := optionalS3(testClient(newFakeAWS(t, map[string]awsResult{call: tc.response})), "NoSuchBucketPolicy", &v, "get-bucket-policy")
			require.ErrorIs(t, err, tc.want)
			assert.Equal(t, tc.found, found)
			assert.Equal(t, tc.policy, v.Policy)
		})
	}
}

func Test_readStateBucket(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		state sbState
		want  stateBucket
	}{
		"作った直後":                  {sbCreated, stateBucket{exists: true}},
		"Public Access Block まで": {sbBlocked, stateBucket{exists: true, publicBlock: true}},
		"段1 が済んだ形":               {sbDone, stateBucket{exists: true, publicBlock: true, versioning: statusEnabled}},
	} {
		t.Run(name+"を読む", func(t *testing.T) {
			t.Parallel()

			got, err := readStateBucket(testClient(newFakeAWS(t, stateBucketReads(t, tc.state))), sbName, sbAccount)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("無ければゼロ値で、ほかの設定を読まない", func(t *testing.T) {
		t.Parallel()

		f := newFakeAWS(t, stateBucketReads(t, sbAbsent))
		got, err := readStateBucket(testClient(f), sbName, sbAccount)
		require.NoError(t, err)
		assert.Equal(t, stateBucket{}, got)
		assert.Equal(t, []string{"s3api get-bucket-versioning"}, f.ops())
	})

	t.Run("段1 に無いものは、すべて名指す", func(t *testing.T) {
		t.Parallel()

		m := stateBucketReads(t, sbDone)
		m["s3api get-bucket-versioning"+sbTarget] = ok(`{"Status":"Suspended","MFADelete":"Enabled"}`)
		m["s3api get-bucket-policy"+sbTarget] = ok(`{"Policy":"{}"}`)
		m["s3api get-bucket-tagging"+sbTarget] = ok(`{"TagSet":[]}`)
		m["s3api get-bucket-lifecycle-configuration"+sbTarget] = ok(`{"Rules":[]}`)
		m["s3api get-object-lock-configuration"+sbTarget] = ok(`{"ObjectLockConfiguration":{"ObjectLockEnabled":"Enabled"}}`)
		m[sbContents] = ok(`{"Versions":[{"Key":"k"}]}`)
		got, err := readStateBucket(testClient(newFakeAWS(t, m)), sbName, sbAccount)
		require.NoError(t, err)
		assert.Equal(t, "版管理が Suspended・MFA Delete が有効である・Bucket Policy が在る・tag が在る・lifecycle が在る・Object Lock が有効である・object か版が在る", got.foreign)
	})

	t.Run("途中で読めなければ、ゼロ値と errAWSFailed", func(t *testing.T) {
		t.Parallel()

		m := stateBucketReads(t, sbDone)
		m["s3api get-bucket-policy"+sbTarget] = s3Error(t, "AccessDenied")
		got, err := readStateBucket(testClient(newFakeAWS(t, m)), sbName, sbAccount)
		require.ErrorIs(t, err, errAWSFailed)
		assert.Equal(t, stateBucket{}, got)
	})
}

func Test_stateBucketDefaults(t *testing.T) {
	t.Parallel()

	at := func(operation string) []string {
		return append([]string{operation}, strings.Fields(sbTarget)...)
	}

	for name, tc := range map[string]struct {
		call     string
		response awsResult
		want     []string
	}{
		"作ったばかりの形なら空":        {sbContents, ok(""), nil},
		"所有権の設定が無い":          {"s3api get-bucket-ownership-controls" + sbTarget, s3Error(t, "OwnershipControlsNotFoundError"), []string{"所有権が BucketOwnerEnforced でない"}},
		"暗号化が SSE-C を拒んでいない": {"s3api get-bucket-encryption" + sbTarget, ok(`{"ServerSideEncryptionConfiguration":{"Rules":[{"ApplyServerSideEncryptionByDefault":{"SSEAlgorithm":"AES256"}}]}}`), []string{"既定の暗号化が、SSE-C を拒む AES256 でない"}},
		"削除の印だけが在る":          {sbContents, ok(`{"DeleteMarkers":[{"Key":"k"}]}`), []string{"object か版が在る"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := stateBucketReads(t, sbCreated)
			m[tc.call] = tc.response
			got, err := stateBucketDefaults(testClient(newFakeAWS(t, m)), at)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("読む間に Bucket が消えれば、空と読まずに errAWSResponse", func(t *testing.T) {
		t.Parallel()

		m := stateBucketReads(t, sbCreated)
		m[sbContents] = s3Error(t, noSuchBucketCode)
		_, err := stateBucketDefaults(testClient(newFakeAWS(t, m)), at)
		require.ErrorIs(t, err, errAWSResponse)
	})
}

func Test_printStateBucketPlan(t *testing.T) {
	t.Parallel()

	const (
		create  = "+ Bucket（"
		warn    = "自分の作りかけでなければ"
		block   = "+ Public Access Block"
		version = "+ 版管理を Enabled"
	)

	for name, tc := range map[string]struct {
		bucket stateBucket
		want   []string
	}{
		"無ければ3つとも":                   {stateBucket{}, []string{create, block, version}},
		"空の Bucket が在れば警告と残り":        {stateBucket{exists: true}, []string{warn, block, version}},
		"残りが版管理だけ":                   {stateBucket{exists: true, publicBlock: true}, []string{warn, version}},
		"残りが Public Access Block だけ": {stateBucket{exists: true, versioning: statusEnabled}, []string{warn, block}},
	} {
		t.Run(name+"を出す", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer
			printStateBucketPlan(&out, "b", testRegion, tc.bucket)
			assert.Contains(t, out.String(), "b（region "+testRegion+"）")

			for _, line := range []string{create, warn, block, version} {
				assert.Equal(t, slices.Contains(tc.want, line), strings.Contains(out.String(), line), line)
			}
		})
	}
}
