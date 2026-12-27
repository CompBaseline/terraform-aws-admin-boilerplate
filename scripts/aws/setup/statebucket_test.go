package main

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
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
	sbBlock    = "s3api put-public-access-block" + sbTarget + " --public-access-block-configuration " + publicBlockArg
	sbVersion  = "s3api put-bucket-versioning" + sbTarget + " --versioning-configuration Status=Enabled"
	sbContents = "s3api list-object-versions" + sbTarget + " --max-keys 1 --no-paginate"
	sbInput    = "tabp\n"
)

// sbState は、段1 のどこまで済んだか。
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

// stateBucketReads は、state の段階の Bucket の、読み取りの応答。
func stateBucketReads(t *testing.T, state sbState) map[string]awsResult {
	t.Helper()

	m := map[string]awsResult{
		"s3api get-bucket-versioning" + sbTarget:              ok(""),
		"s3api get-public-access-block" + sbTarget:            s3Error(t, "NoSuchPublicAccessBlockConfiguration"),
		"s3api get-bucket-policy" + sbTarget:                  s3Error(t, "NoSuchBucketPolicy"),
		"s3api get-bucket-tagging" + sbTarget:                 s3Error(t, "NoSuchTagSet"),
		"s3api get-bucket-lifecycle-configuration" + sbTarget: s3Error(t, "NoSuchLifecycleConfiguration"),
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

// stateBucketWorld は、Bucket が state の段階に在り、書き込みごとに次の段階へ進む状態。
func stateBucketWorld(t *testing.T, state sbState) *fakeAWS {
	t.Helper()

	m := stateBucketReads(t, state)
	maps.Copy(m, map[string]awsResult{"sts get-caller-identity": ok(callerUser), sbCreate: ok(`{}`), sbBlock: ok(""), sbVersion: ok("")})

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
		})
	}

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
		"版管理が Suspended なら":  {"get-bucket-versioning" + sbTarget, `{"Status":"Suspended"}`, "版管理が Suspended"},
		"所有権が違えば":            {"get-bucket-ownership-controls" + sbTarget, `{"OwnershipControls":{"Rules":[{"ObjectOwnership":"ObjectWriter"}]}}`, "所有権が"},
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

	for call := range stateBucketReads(t, sbCreated) {
		t.Run(strings.Fields(call)[1]+" を権限の不足で読めなければ、無いと読まずに errAWSFailed で書かない", func(t *testing.T) {
			t.Parallel()

			f := stateBucketWorld(t, sbCreated)
			f.responses[call] = s3Error(t, "AccessDenied")
			_, err := runStateBucket(t, f, sbAccount, sbInput)
			require.ErrorIs(t, err, errAWSFailed)
			assert.Empty(t, f.writes())
		})
	}

	t.Run("確認の間に状態が変われば errPrecondition で書かない", func(t *testing.T) {
		t.Parallel()

		f := stateBucketWorld(t, sbCreated)
		versioning := "s3api get-bucket-versioning" + sbTarget
		f.seq = map[string][]awsResult{versioning: {s3Error(t, noSuchBucketCode)}}
		_, err := runStateBucket(t, f, sbAccount, sbInput)
		require.ErrorIs(t, err, errPrecondition)
		assert.Empty(t, f.writes())
	})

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

		var got []string
		for _, m := range regexp.MustCompile(`to = module\.state_backend\.module\.s3\.(\S+)`).FindAllStringSubmatch(string(src), -1) {
			got = append(got, m[1])
		}

		assert.ElementsMatch(t, []string{
			"aws_s3_bucket.this", "aws_s3_bucket_ownership_controls.this",
			"aws_s3_bucket_public_access_block.this", "aws_s3_bucket_versioning.this",
		}, got)
	})
}
