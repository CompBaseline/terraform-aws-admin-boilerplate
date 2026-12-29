// Package publishedrelease は、公開済みの Release が、origin のタグの commit と、達成の記録に結びつくかの照合を持つ。
// 読むだけで、タグも Release も書かない。
package publishedrelease

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"strings"

	"scripts/lib/releaserecord"
	"scripts/lib/xerrors"
)

// RecordAsset は、Release に添える記録の asset の名前。
const RecordAsset = "release-record.json"

const (
	cmdRevParse = "rev-parse"
	flagVerify  = "--verify"
	flagRepo    = "--repo"
	tagsPrefix  = "refs/tags/"
	peelSuffix  = "^{}"
)

// 照合の誤り。
var (
	ErrNoTag = xerrors.New("❌ タグがありません")
	// ErrTagDiffers は、タグは origin に在るが、手元の同名のタグの commit と違うことを表す。
	ErrTagDiffers = xerrors.New("❌ 手元のタグが origin のタグと違います。どちらが正しいかを人が確かめてください")
	ErrRecord     = xerrors.New("❌ 記録が、タグと結びつく達成の記録ではありません")
	ErrNoRelease  = xerrors.New("❌ タグの Release か記録の asset がありません。先に make tag-resume で揃えてください")
	ErrDraft      = xerrors.New("❌ タグの Release が下書きです。公開するか消すかを人が決めてから打ち直してください")
	ErrResponse   = xerrors.New("❌ Release の応答を読めません")
	ErrRepo       = xerrors.New("❌ git の origin と gh の対象のリポジトリが違います")
	ErrRemoteRef  = xerrors.New("❌ origin の ref を読めません")
)

var githubRemote = regexp.MustCompile(`^(?:https://github\.com/|git@github\.com:|ssh://git@github\.com/)([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+?)(?:\.git)?/?$`)

// Runner は、照合が外へ問う口。
type Runner struct {
	// Output は、コマンドの標準出力を返す（Output 関数）。
	Output func(name string, args ...string) (string, error)
	// RemoteRef は、origin の ref（完全名）の commit を返す（[Host] の返すもの）。無ければ found は偽。
	RemoteRef func(ref string) (sha string, found bool, err error)
	// FetchTag は、origin のタグ tag だけを手元へ取り寄せる。手元に違う同名のタグが在れば、書き換えずに誤りを返す。
	FetchTag func(tag string) error
}

// Tag は、origin に在ることを確かめたタグ。
type Tag struct {
	// Repo は、照らしたリポジトリ（`<owner>/<repo>`）。
	Repo string
	// SHA・Tree は、タグの commit と木。
	SHA, Tree string
}

// ResolveTag は、タグ tag が origin に在り、取り寄せた手元のタグが同じ commit を指すことを確かめて返す。手元にだけ在る
// タグは ErrNoTag、commit の違うタグは ErrTagDiffers。
func ResolveTag(r Runner, tag string) (Tag, error) {
	repo, err := ResolveRepo(r.Output)
	if err != nil {
		return Tag{}, err
	}

	ref := tagsPrefix + tag

	sha, found, err := r.RemoteRef(ref)
	if err != nil {
		return Tag{}, err
	}

	if !found {
		return Tag{}, xerrors.Wrapf(ErrNoTag, "origin に %s がありません", tag)
	}

	// 取り寄せは手元のタグを上書きしないので、食い違うと取り寄せから失敗する。その失敗も、読めた手元の commit で見分ける。
	fetchErr := r.FetchTag(tag)

	local, err := r.Output("git", cmdRevParse, flagVerify, ref+"^{commit}")
	if err == nil && strings.TrimSpace(local) != sha {
		return Tag{}, xerrors.Join(xerrors.Wrapf(ErrTagDiffers, "手元の %s は %s、origin は %s", tag, strings.TrimSpace(local), sha), fetchErr)
	}

	if fetchErr != nil {
		return Tag{}, fetchErr
	}

	if err != nil {
		return Tag{}, err
	}

	tree, err := r.Output("git", cmdRevParse, flagVerify, ref+"^{tree}")
	if err != nil {
		return Tag{}, err
	}

	return Tag{Repo: repo, SHA: sha, Tree: strings.TrimSpace(tree)}, nil
}

// Check は、タグ tag が origin に在り、その公開済みの Release に、タグの commit と版に結びつく達成の記録が添えて
// あることを確かめ、照らしたリポジトリとタグの commit を返す。
func Check(r Runner, tag string) (string, string, error) {
	t, err := ResolveTag(r, tag)
	if err != nil {
		return "", "", err
	}

	if err := checkRelease(r, t.Repo, tag); err != nil {
		return "", "", err
	}

	rec, err := ReadRecord(r, t.Repo, tag)
	if err != nil {
		return "", "", err
	}

	if err := CheckRecord(rec, tag, t.SHA, t.Tree); err != nil {
		return "", "", err
	}

	return t.Repo, t.SHA, nil
}

// ReadRecord は、タグ tag の Release に添えた記録を読む。記録の形でなければ ErrRecord、取り寄せられなければその誤り。
func ReadRecord(r Runner, repo, tag string) (releaserecord.Record, error) {
	body, err := r.Output("gh", "release", "download", tag, flagRepo, repo, "--pattern", RecordAsset, "--output", "-")
	if err != nil {
		return releaserecord.Record{}, err
	}

	return ParseRecord(tag+" の "+RecordAsset, []byte(body))
}

// checkRelease は、タグ tag の公開済みの Release に記録の asset が添えてあることを確かめる（Lookup）。Release か
// asset が無いときは ErrNoRelease を返す。
func checkRelease(r Runner, repo, tag string) error {
	found, assets, err := Lookup(r, repo, tag)
	if err != nil {
		return err
	}

	if !found {
		return xerrors.Wrapf(ErrNoRelease, "%s の Release がありません", tag)
	}

	if !slices.Contains(assets, RecordAsset) {
		return xerrors.Wrapf(ErrNoRelease, "%s の %s", tag, RecordAsset)
	}

	return nil
}

// Lookup は、タグ tag の Release を名指しで読み、在るかと、添えてある asset の名前を返す。無ければ found は偽。
// 下書きなら ErrDraft、別のタグの Release か形の違う応答なら ErrResponse、読めなければその誤りを返す。
func Lookup(r Runner, repo, tag string) (bool, []string, error) {
	out, err := r.Output("gh", "release", "view", tag, flagRepo, repo, "--json", "tagName,isDraft,assets")
	if releaseNotFound(err) {
		return false, nil, nil
	}

	if err != nil {
		return false, nil, err
	}

	var rel struct {
		TagName *string `json:"tagName"`
		IsDraft *bool   `json:"isDraft"`
		Assets  *[]struct {
			Name string `json:"name"`
		} `json:"assets"`
	}
	if err := json.Unmarshal([]byte(out), &rel); err != nil || rel.TagName == nil || rel.IsDraft == nil || rel.Assets == nil {
		return false, nil, xerrors.Wrapf(ErrResponse, "%s（%q）", tag, strings.TrimSpace(out))
	}

	if *rel.TagName != tag {
		return false, nil, xerrors.Wrapf(ErrResponse, "%s を読んで %s の Release が返りました", tag, *rel.TagName)
	}

	if *rel.IsDraft {
		return false, nil, xerrors.Wrap(ErrDraft, tag)
	}

	names := make([]string, 0, len(*rel.Assets))
	for _, a := range *rel.Assets {
		if a.Name == "" {
			return false, nil, xerrors.Wrapf(ErrResponse, "%s の asset に名前の無いものがあります", tag)
		}

		names = append(names, a.Name)
	}

	return true, names, nil
}

// releaseNotFound は、gh が「Release が無い」と答えて失敗したか（標準エラー出力が gh の not found の文言の1行だけか）を
// 返す。末尾の改行1つ（\n か \r\n）だけを除いて比べ、その文言を含むほかの失敗は含めない。
func releaseNotFound(err error) bool {
	stderr := ExitStderr(err)
	if s, ok := strings.CutSuffix(stderr, "\r\n"); ok {
		stderr = s
	} else {
		stderr = strings.TrimSuffix(stderr, "\n")
	}

	return stderr == "release not found"
}

// CheckRecord は、版・commit・木に結びつく達成の記録かを確かめる。宣言が求める全部の行が在るかは、記録を作る判定が
// 確かめる（docs/setup/release.md の tag-resume）。
func CheckRecord(rec releaserecord.Record, tag, sha, tree string) error {
	switch {
	case !rec.Met || rec.Release != tag || rec.SHA != sha:
		return xerrors.Wrapf(ErrRecord, "%s（記録の版 %s・commit %s・達成 %t、タグの commit %s）", tag, rec.Release, rec.SHA, rec.Met, sha)
	case rec.Version != 1 || rec.Verify.ID < 1 || rec.Drift.ID < 1 || rec.Verify.Attempt != 1 || rec.Drift.Attempt != 1 ||
		rec.Tree != tree || len(rec.Problems) > 0 || len(rec.Usecases) == 0:
		return xerrors.Wrapf(ErrRecord, "%s: 記録の版・run・attempt・木・usecase が欠けているかタグと合わないか、問題が残っています", tag)
	}

	for _, u := range rec.Usecases {
		if !u.Met || u.Name == "" || len(u.Rows) == 0 {
			return xerrors.Wrapf(ErrRecord, "%s: usecase %q が達成でありません", tag, u.Name)
		}

		for _, row := range u.Rows {
			if row.Status != releaserecord.Met || row.Check == "" || row.Unit == "" {
				return xerrors.Wrapf(ErrRecord, "%s: %s の %q・%q が達成でありません", tag, u.Name, row.Check, row.Unit)
			}
		}
	}

	return nil
}

// ParseRecord は、記録の JSON を読む。未知のキーと余分な値は読めない記録とする。p は誤りの文に出すだけ。
func ParseRecord(p string, raw []byte) (releaserecord.Record, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var rec releaserecord.Record
	if err := dec.Decode(&rec); err != nil {
		return releaserecord.Record{}, xerrors.Wrapf(ErrRecord, "%s: %v", p, err)
	}
	if _, err := dec.Token(); !xerrors.Is(err, io.EOF) {
		return releaserecord.Record{}, xerrors.Wrapf(ErrRecord, "%s: 記録の後に余分な値があります", p)
	}

	return rec, nil
}

// ResolveRepo は、git の origin（fetch と push のすべての URL）と gh の対象（GH_REPO の上書きを含む）が同じ GitHub の
// リポジトリであることを確かめ、その `<owner>/<repo>` を返す。違えば、タグを push する先と証跡を集める先が分かれる
// ので ErrRepo。
func ResolveRepo(out func(name string, args ...string) (string, error)) (string, error) {
	gh, err := out("gh", "repo", "view", "--json", "nameWithOwner", "--jq", ".nameWithOwner")
	if err != nil {
		return "", err
	}
	repo := strings.TrimSpace(gh)
	for _, args := range [][]string{{"remote", "get-url", "--all", "origin"}, {"remote", "get-url", "--push", "--all", "origin"}} {
		urls, err := out("git", args...)
		if err != nil {
			return "", err
		}
		lines := strings.Fields(urls)
		if len(lines) == 0 {
			return "", xerrors.Wrapf(ErrRepo, "git %s が URL を返しません", strings.Join(args, " "))
		}
		for _, u := range lines {
			m := githubRemote.FindStringSubmatch(u)
			if m == nil {
				return "", xerrors.Wrapf(ErrRepo, "origin の %q は GitHub のリポジトリの URL ではありません", u)
			}
			if !strings.EqualFold(m[1], repo) {
				return "", xerrors.Wrapf(ErrRepo, "origin %s・gh %s", m[1], repo)
			}
		}
	}

	return repo, nil
}
