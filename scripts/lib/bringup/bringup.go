// Package bringup は、environment の宣言（`.github/settings/environments.json`）が、足している途中の env として名指すもの
// （ADR-0026 決定49）を読む。
//
// 名指しは、environment の行の鍵 [ReviewersKey] が表す。足している間だけの承認者を、常設の `reviewers` と別の鍵に置くので、
// 足し終えたときに外すものが鍵で分かる。
package bringup

import (
	"bytes"
	"encoding/json"
	"slices"

	"scripts/lib/cientry"
	"scripts/lib/xerrors"
)

const (
	// File は、environment の宣言のリポジトリ直下からの位置。
	File = ".github/settings/environments.json"
	// ReviewersKey は、env を足している間だけの承認者の鍵。
	ReviewersKey = "bringing_up_reviewers"
	// Reviewer は、ReviewersKey の一覧に書ける唯一の値。
	Reviewer = "repository-owner"
)

// ErrDecl は、名指しを読めないか、名指しが規則に反すること。
var ErrDecl = xerrors.New("足している途中の env の名指しを読めません")

// NamedEnv は、environment の宣言の本文 src で [ReviewersKey] を持つ行の名前から、名指された env を返します。その鍵を持つ行が
// 無ければ空。行が object でない、行の鍵が重複する、値が [Reviewer] ちょうど1つの一覧でない、行の名前から env を決められない、2つ以上の env を名指す —— は [ErrDecl]。
func NamedEnv(src []byte) (string, error) {
	var srcs []json.RawMessage
	if err := json.Unmarshal(src, &srcs); err != nil {
		return "", xerrors.Wrapf(ErrDecl, "%v", err)
	}
	named := ""
	for i, s := range srcs {
		row, err := rowOf(s)
		if err != nil {
			return "", xerrors.Wrapf(err, "%d 件目の environment", i+1)
		}
		raw, ok := row[ReviewersKey]
		if !ok {
			continue
		}
		env, err := rowEnv(row["name"], raw)
		if err != nil {
			return "", xerrors.Wrapf(err, "%d 件目の environment", i+1)
		}
		if named != "" && named != env {
			return "", xerrors.Wrapf(ErrDecl, "%s が2つの env（%s と %s）に在ります。足せるのは一度に1つです", ReviewersKey, named, env)
		}
		named = env
	}
	return named, nil
}

// approverRoles は、env の role のうち、env のデプロイブランチからだけ引き受けられるもの（ADR-0025 決定14）を返します。立ち上げの間は、
// この role の environment の全部に承認者を置く（ADR-0026 決定49）。
func approverRoles(env string) []string {
	return slices.DeleteFunc(cientry.RolesFor(env), func(role string) bool { return cientry.RoleSuffixOf("-"+role, cientry.EventPullRequest) })
}

// ApproverEnvironments は、env の立ち上げの間に承認者を置く environment の名前を返します。
func ApproverEnvironments(env string) []string {
	roles := approverRoles(env)
	out := make([]string, 0, len(roles))
	for _, role := range roles {
		out = append(out, env+"-"+role)
	}
	return out
}

// rowOf は、environment の行 src の鍵と値を返します。encoding/json は重複した鍵の後の値を黙って採るので、重複は [ErrDecl]。
func rowOf(src json.RawMessage) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(src))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, xerrors.Wrapf(ErrDecl, "行が object ではありません: %s", src)
	}
	row := map[string]json.RawMessage{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, xerrors.Wrapf(ErrDecl, "%v", err)
		}
		key, _ := tok.(string)
		if _, dup := row[key]; dup {
			return nil, xerrors.Wrapf(ErrDecl, "鍵 %q が重複しています", key)
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, xerrors.Wrapf(ErrDecl, "%s: %v", key, err)
		}
		row[key] = v
	}
	return row, nil
}

// rowEnv は、[ReviewersKey] の値 raw を確かめ、environment の名前 name の env を返します。
func rowEnv(name, raw json.RawMessage) (string, error) {
	var reviewers []string
	if err := json.Unmarshal(raw, &reviewers); err != nil || !slices.Equal(reviewers, []string{Reviewer}) {
		return "", xerrors.Wrapf(ErrDecl, "%s は [%q] でなければなりません", ReviewersKey, Reviewer)
	}
	var s string
	if err := json.Unmarshal(name, &s); err != nil {
		return "", xerrors.Wrapf(ErrDecl, "name を読めません: %v", err)
	}
	env, _, ok := cientry.SplitEnvironment(s)
	if !ok {
		return "", xerrors.Wrapf(ErrDecl, "environment %q の名前から env を決められません", s)
	}
	return env, nil
}
