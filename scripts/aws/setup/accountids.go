package main

import (
	"encoding/json"
	"io"
	"regexp"
	"strings"

	"scripts/lib/xerrors"
)

// accountIDsParameter は、メンバーアカウントの ID の parameter の名前の、project の後ろ（organization-baseline の
// internal/account-ids）。
const accountIDsParameter = "/organization-baseline/account-ids"

// accountIDsEnv は、メンバーアカウントの ID の parameter の env の名前の形。出力に env の名前を出すので、形を限る。
var accountIDsEnv = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// orgIdentity は、organizations describe-organization から読む、組織の ID と管理アカウントの ID。
type orgIdentity struct {
	id         string
	management string
}

// readOrgIdentity は、組織の管理アカウントの ID が12桁であることまでを確かめる。組織の ID の形は、使う側が確かめる。
func readOrgIdentity(c *client) (orgIdentity, error) {
	var org struct {
		Organization struct {
			ID              string `json:"Id"`
			MasterAccountID string `json:"MasterAccountId"`
		} `json:"Organization"`
	}

	if err := c.read(&org, "organizations", "describe-organization"); err != nil {
		return orgIdentity{}, quietAWS("organizations describe-organization", err)
	}

	if !accountID.MatchString(org.Organization.MasterAccountID) {
		return orgIdentity{}, xerrors.Wrap(errAWSResponse, "organizations describe-organization: 管理アカウントの ID を読めません")
	}

	return orgIdentity{id: org.Organization.ID, management: org.Organization.MasterAccountID}, nil
}

// readAccountIDs は、env からアカウントの ID への対応表。client の region の readAccountIDsParameter の対応表の managementEnv に
// management を上書きで足す（env の root の local.account_ids と同じ解き方）。
func readAccountIDs(c *client, partition, project, management string) (map[string]string, error) {
	ids, err := readAccountIDsParameter(c, c.region, partition, project, management)
	if err != nil {
		return nil, err
	}

	ids[managementEnv] = management

	return ids, nil
}

// readAccountIDsParameter は、管理アカウント management が RAM で組織へ共有する、メンバーアカウントの ID の parameter
// （organization-baseline の internal/account-ids）を、region の完全な ARN で読んだ対応表。何も足さない。値が JSON の object
// でないか、同じ env が2回現れるか、env の名前か ID の形に当たらない項目が1つでも在れば errAWSResponse。
func readAccountIDsParameter(c *client, region, partition, project, management string) (map[string]string, error) {
	name := "arn:" + partition + ":ssm:" + region + ":" + management + ":parameter/" + project + accountIDsParameter

	var param struct {
		Parameter struct {
			Value string `json:"Value"`
		} `json:"Parameter"`
	}

	if err := c.readIn(region, &param, "ssm", "get-parameter", "--name", name); err != nil {
		return nil, quietAWS("ssm get-parameter", err)
	}

	ids, ok := decodeAccountIDs(param.Parameter.Value)
	if !ok {
		return nil, xerrors.Wrap(errAWSResponse, "ssm get-parameter: メンバーアカウントの ID の parameter を読めません")
	}

	for env, id := range ids {
		if !accountIDsEnv.MatchString(env) || !accountID.MatchString(id) {
			return nil, xerrors.Wrap(errAWSResponse, "ssm get-parameter: メンバーアカウントの ID の parameter に、12桁でない ID か形に当たらない env が在ります")
		}
	}

	return ids, nil
}

// decodeAccountIDs は、文字列の値だけを持つ JSON の object を読む。object でない、値が文字列でない、同じ key が2回現れる、
// 後ろに余りが在る、のどれかなら false。json.Unmarshal は重なった key を後勝ちで黙って読むので、使わない。
func decodeAccountIDs(value string) (map[string]string, bool) {
	dec := json.NewDecoder(strings.NewReader(value))

	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, false
	}

	ids := map[string]string{}

	for dec.More() {
		tok, err := dec.Token()
		key, isKey := tok.(string)

		if err != nil || !isKey {
			return nil, false
		}

		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil || len(raw) == 0 || raw[0] != '"' {
			return nil, false
		}

		var id string
		if err := json.Unmarshal(raw, &id); err != nil {
			return nil, false
		}

		if _, dup := ids[key]; dup {
			return nil, false
		}

		ids[key] = id
	}

	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, false
	}

	if _, err := dec.Token(); err != io.EOF {
		return nil, false
	}

	return ids, true
}

// requireEnvAccount は、caller のアカウントが、組織の管理アカウントが共有するアカウントの ID の一覧（admin は管理アカウント）の
// -env の ID と同じことを求める。違うか、一覧に -env が無ければ errPrecondition、一覧で2つの env が同じアカウントに解ければ
// errAWSResponse（別の env の資格情報で照合が通る）。
func requireEnvAccount(o options, c *client, caller auditCaller) error {
	org, err := readOrgIdentity(c)
	if err != nil {
		return err
	}

	ids, err := readAccountIDs(c, caller.partition, o.project, org.management)
	if err != nil {
		return err
	}

	if _, err := memberEnvsByID(ids, org.management); err != nil {
		return err
	}

	want, ok := ids[o.env]
	if !ok {
		return xerrors.Wrap(errPrecondition, "共有のアカウントの ID の一覧に、env "+o.env+" がありません")
	}

	if caller.account != want {
		return xerrors.Wrap(errPrecondition, "資格情報のアカウントは、共有の一覧の env "+o.env+" のアカウントではありません。そのアカウントの profile を渡してください")
	}

	return nil
}

// readEnvCaller は、資格情報のアカウントを読み、-env のアカウントであること（requireEnvAccount）を確かめて返す。
func readEnvCaller(o options, c *client) (auditCaller, error) {
	caller, err := readCaller(c)
	if err != nil {
		return auditCaller{}, quietAWS("sts get-caller-identity", err)
	}

	if err := requireEnvAccount(o, c, caller); err != nil {
		return auditCaller{}, err
	}

	return caller, nil
}
