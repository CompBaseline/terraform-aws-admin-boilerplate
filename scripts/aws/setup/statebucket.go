package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"scripts/lib/tfoutput"
	"scripts/lib/xerrors"
)

const (
	stateBucketEnv   = "admin"
	noSuchBucketCode = "NoSuchBucket"
	flagExpectOwner  = "--expected-bucket-owner"
	s3apiService     = "s3api"
	statusEnabled    = "Enabled"
	publicBlockArg   = "BlockPublicAcls=true,IgnorePublicAcls=true,BlockPublicPolicy=true,RestrictPublicBuckets=true"
)

// 暗号化・policy・lifecycle・tag は段4 の apply が置く（docs/setup/bootstrap.md の段1）。
var stateBucketWrites = []string{"s3api create-bucket", "s3api put-public-access-block", "s3api put-bucket-versioning"}

type stateBucket struct {
	exists      bool
	publicBlock bool
	versioning  string
	// foreign は、段1 の途中の空の Bucket には無いもの。空でなければ書かない。
	foreign string
}

func (b stateBucket) done() bool {
	return b.exists && b.publicBlock && b.versioning == statusEnabled && b.foreign == ""
}

// optionalS3 は、notFound の error code なら false, nil を返す。未設定の版管理や空の Bucket の版の一覧など、応答の本文が
// 空の成功では v に触れず true, nil を返す。
func optionalS3(c *client, notFound string, v any, args ...string) (bool, error) {
	r, err := c.call("", append([]string{s3apiService}, args...)...)
	if err != nil {
		if xerrors.Is(err, errAWSFailed) && errorCode(r.stderr, "") == notFound {
			return false, nil
		}

		return false, err
	}

	body := bytes.TrimSpace(r.stdout)
	if len(body) == 0 {
		return true, nil
	}

	// null は v をゼロ値のまま成功させ、設定が無いと読み違える。
	if body[0] != '{' {
		return false, xerrors.Wrap(errAWSResponse, "aws "+s3apiService+" "+args[0]+": JSON の object ではありません")
	}

	if err := json.Unmarshal(body, v); err != nil {
		return false, xerrors.Join(errAWSResponse, xerrors.Wrap(err, "aws "+s3apiService+" "+args[0]))
	}

	return true, nil
}

func readStateBucket(c *client, bucket, account string) (stateBucket, error) {
	var (
		b          stateBucket
		foreign    []string
		versioning struct {
			Status    string `json:"Status"`
			MFADelete string `json:"MFADelete"`
		}
		block struct {
			Config struct {
				BlockPublicAcls       bool `json:"BlockPublicAcls"`
				IgnorePublicAcls      bool `json:"IgnorePublicAcls"`
				BlockPublicPolicy     bool `json:"BlockPublicPolicy"`
				RestrictPublicBuckets bool `json:"RestrictPublicBuckets"`
			} `json:"PublicAccessBlockConfiguration"`
		}
		target = []string{flagBucket, bucket, flagExpectOwner, account}
	)

	at := func(operation string) []string { return append([]string{operation}, target...) }

	exists, err := optionalS3(c, noSuchBucketCode, &versioning, at("get-bucket-versioning")...)
	if err != nil || !exists {
		return stateBucket{}, err
	}

	b.exists, b.versioning = true, versioning.Status
	if b.versioning != "" && b.versioning != statusEnabled {
		foreign = append(foreign, "版管理が "+b.versioning)
	}

	if versioning.MFADelete == statusEnabled {
		foreign = append(foreign, "MFA Delete が有効である")
	}

	if _, err := optionalS3(c, "NoSuchPublicAccessBlockConfiguration", &block, at("get-public-access-block")...); err != nil {
		return stateBucket{}, err
	}

	b.publicBlock = block.Config.BlockPublicAcls && block.Config.IgnorePublicAcls && block.Config.BlockPublicPolicy && block.Config.RestrictPublicBuckets

	for _, s := range []struct{ operation, notFound, label string }{
		{"get-bucket-policy", "NoSuchBucketPolicy", "Bucket Policy が在る"},
		{"get-bucket-tagging", "NoSuchTagSet", "tag が在る"},
		{"get-bucket-lifecycle-configuration", "NoSuchLifecycleConfiguration", "lifecycle が在る"},
		{"get-object-lock-configuration", "ObjectLockConfigurationNotFoundError", "Object Lock が有効である"},
	} {
		found, err := optionalS3(c, s.notFound, &struct{}{}, at(s.operation)...)
		if err != nil {
			return stateBucket{}, err
		}

		if found {
			foreign = append(foreign, s.label)
		}
	}

	more, err := stateBucketDefaults(c, at)
	if err != nil {
		return stateBucket{}, err
	}

	b.foreign = strings.Join(append(foreign, more...), "・")

	return b, nil
}

// stateBucketDefaults は、所有権・既定の暗号化・中身のうち、段1 で作ったばかりの Bucket と違うもの。
func stateBucketDefaults(c *client, at func(string) []string) ([]string, error) {
	var (
		foreign   []string
		ownership struct {
			Controls struct {
				Rules []struct {
					ObjectOwnership string `json:"ObjectOwnership"`
				} `json:"Rules"`
			} `json:"OwnershipControls"`
		}
		encryption struct {
			Config struct {
				Rules []struct {
					Default struct {
						Algorithm string `json:"SSEAlgorithm"`
					} `json:"ApplyServerSideEncryptionByDefault"`
					Blocked struct {
						Types []string `json:"EncryptionType"`
					} `json:"BlockedEncryptionTypes"`
				} `json:"Rules"`
			} `json:"ServerSideEncryptionConfiguration"`
		}
		contents struct {
			Versions      []json.RawMessage `json:"Versions"`
			DeleteMarkers []json.RawMessage `json:"DeleteMarkers"`
		}
	)

	if _, err := optionalS3(c, "OwnershipControlsNotFoundError", &ownership, at("get-bucket-ownership-controls")...); err != nil {
		return nil, err
	}

	if r := ownership.Controls.Rules; len(r) != 1 || r[0].ObjectOwnership != "BucketOwnerEnforced" {
		foreign = append(foreign, "所有権が BucketOwnerEnforced でない")
	}

	if _, err := optionalS3(c, "ServerSideEncryptionConfigurationNotFoundError", &encryption, at("get-bucket-encryption")...); err != nil {
		return nil, err
	}

	if r := encryption.Config.Rules; len(r) != 1 || r[0].Default.Algorithm != "AES256" || !slices.Contains(r[0].Blocked.Types, "SSE-C") {
		foreign = append(foreign, "既定の暗号化が、SSE-C を拒む AES256 でない")
	}

	found, err := optionalS3(c, noSuchBucketCode, &contents, append(at("list-object-versions"), "--max-keys", "1", flagNoPaginate)...)
	if err != nil {
		return nil, err
	}

	// 読んでいる間に消えた Bucket を、空の Bucket と読み違えない。
	if !found {
		return nil, xerrors.Wrap(errAWSResponse, "state Bucket が、読んでいる間に無くなりました")
	}

	if len(contents.Versions)+len(contents.DeleteMarkers) > 0 {
		foreign = append(foreign, "object か版が在る")
	}

	return foreign, nil
}

// createStateBucket は、bootstrap の段1。state Bucket を作り、Public Access Block と版管理を置く。途中で止まった後の
// 起動は、空の Bucket に足りない設定だけを置く。
func createStateBucket(o options, c *client, t *terminal) error {
	account, err := callerAccount(c)
	if err != nil {
		return err
	}

	bucket := tfoutput.BucketName(o.project, stateBucketEnv, tfoutput.BucketState, account, c.region)

	before, err := readStateBucket(c, bucket, account)
	if err != nil {
		return err
	}

	if before.foreign != "" {
		return xerrors.Wrap(errPrecondition, "state Bucket が段1 の途中の形ではありません（"+before.foreign+"）。段4 の apply の後なら段1 は済んでいます。そうでなければ、誰が作った Bucket かを確かめてください")
	}

	if before.done() {
		fmt.Fprintln(t.out, "✅ state Bucket は既に段1 の形です。書き込みません")

		return nil
	}

	if err := requireNoOrg(c); err != nil {
		return err
	}

	// Bucket の名前はアカウントの ID を含むので、ID の入力より先に見せない。
	if err := t.confirmAccount(account); err != nil {
		return err
	}

	printStateBucketPlan(t.out, bucket, c.region, before)

	if err := t.confirm(o.project); err != nil {
		return err
	}

	// 入力を待つ間に組織ができることも在る。
	if err := requireNoOrg(c); err != nil {
		return err
	}

	now, err := readStateBucket(c, bucket, account)
	if err != nil {
		return err
	}

	if now != before {
		return xerrors.Wrap(errPrecondition, "確認の間に state Bucket の状態が変わりました。もう一度起動してください")
	}

	if err := writeStateBucket(c, bucket, account, before); err != nil {
		return xerrors.Wrap(err, "段1 は途中です。同じ入口をもう一度起動すると、今の状態を読み、足りないものだけを置きます")
	}

	if err := reread(o, func() (bool, error) {
		got, err := readStateBucket(c, bucket, account)

		return got.done(), err
	}); err != nil {
		return xerrors.Wrap(err, "書いた後の state Bucket が段1 の形になっていません")
	}

	fmt.Fprintln(t.out, "✅ state Bucket を置き、読み直して確かめました。make setup-bootstrap-verify PROFILE=<profile> STAGE=stage1 で段1 の完了を確かめてください")

	return nil
}

func printStateBucketPlan(w io.Writer, bucket, region string, b stateBucket) {
	fmt.Fprintf(w, "# state Bucket %s（region %s）に書き込むもの\n", bucket, region)

	if b.exists {
		fmt.Fprintln(w, "  ⚠️ 同じ名前の空の Bucket が既に在ります。自分の作りかけでなければ、ここで止めてください")
	} else {
		fmt.Fprintln(w, "  + Bucket（account-regional、BucketOwnerEnforced）")
	}

	if !b.exists || !b.publicBlock {
		fmt.Fprintln(w, "  + Public Access Block の4項目を true")
	}

	if b.versioning != statusEnabled {
		fmt.Fprintln(w, "  + 版管理を Enabled")
	}
}

func writeStateBucket(c *client, bucket, account string, b stateBucket) error {
	if !b.exists {
		args := []string{s3apiService, "create-bucket", flagBucket, bucket, "--bucket-namespace", "account-regional", "--object-ownership", "BucketOwnerEnforced"}
		// us-east-1 は LocationConstraint の値に無く、省くとそこに作られる。
		if c.region != usEast1Region {
			args = append(args, "--create-bucket-configuration", "LocationConstraint="+c.region)
		}

		if err := c.write(args...); err != nil {
			return err
		}
	}

	if !b.exists || !b.publicBlock {
		if err := c.write(s3apiService, "put-public-access-block", flagBucket, bucket, flagExpectOwner, account, "--public-access-block-configuration", publicBlockArg); err != nil {
			return err
		}
	}

	if b.versioning == statusEnabled {
		return nil
	}

	return c.write(s3apiService, "put-bucket-versioning", flagBucket, bucket, flagExpectOwner, account, "--versioning-configuration", "Status="+statusEnabled)
}
