package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"

	"scripts/lib/atomicwrite"
	"scripts/lib/branchdecl"
	"scripts/lib/ghactions"
	"scripts/lib/publishedrelease"
	"scripts/lib/workdir"
	"scripts/lib/xerrors"
)

// startCommit は、起動の commit を持つ環境変数の名前（GitHub Actions が入れる）。
const startCommit = "GITHUB_SHA"

var errRelease = xerrors.New("❌ 起動の commit は、公開できるリリースではありません")

// release は、ページに出す版と commit です。
type release struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
}

// runReleased は、起動の commit が、公開済みの Release の1つにちょうど結びつくことを確かめ、その版と commit を out に
// 書きます。確かめられなければ、前の回の out も残さない。
func runReleased(d deps, out string) error {
	file, err := workdir.Resolve(d.root, out)
	if err != nil {
		return xerrors.Join(errUsage, err)
	}
	if err := os.Remove(file); err != nil && !xerrors.Is(err, os.ErrNotExist) {
		return xerrors.Join(errRelease, err)
	}
	sha, err := startedCommit(d)
	if err != nil {
		return err
	}
	tag, err := releaseTag(d.release, sha)
	if err != nil {
		return err
	}
	_, got, err := publishedrelease.Check(d.release, tag)
	if err != nil {
		return xerrors.Join(errRelease, err)
	}
	if got != sha {
		return xerrors.Wrapf(errRelease, "%s の commit が %s から %s へ変わりました", tag, sha, got)
	}
	body, err := jsonText(release{Version: tag, Commit: sha})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		return xerrors.Join(errRelease, err)
	}
	if err := atomicwrite.Apply(map[string]string{file: body}, filePerm); err != nil {
		return err
	}
	_, err = io.WriteString(d.out, "✅ "+toolName+" released: 起動の commit は公開済みのリリース "+tag+" です\n")

	return xerrors.Wrap(err, "標準出力")
}

// startedCommit は、起動の commit を返します。HEAD がそれと違うか、作業ツリーに差分が在れば errRelease。
func startedCommit(d deps) (string, error) {
	sha := environ(d.environ, startCommit)
	if !ghactions.FullSHA.MatchString(sha) {
		return "", xerrors.Wrapf(errRelease, "%s（%q）が commit の名前ではありません", startCommit, sha)
	}
	head, err := headCommit(d)
	if err != nil {
		return "", err
	}
	if head != sha {
		return "", xerrors.Wrapf(errRelease, "HEAD は %s、起動の commit は %s です", head, sha)
	}

	return sha, nil
}

// headCommit は、差分の無い作業ツリーの HEAD の commit を返します。
func headCommit(d deps) (string, error) {
	head, err := d.release.Output("git", "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", xerrors.Join(errRelease, err)
	}
	status, err := d.release.Output("git", "status", "--porcelain")
	if err != nil {
		return "", xerrors.Join(errRelease, err)
	}
	if status != "" {
		return "", xerrors.Wrapf(errRelease, "作業ツリーに、commit していない変更があります:\n%s", status)
	}

	return strings.TrimSpace(head), nil
}

func environ(env []string, name string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			return v
		}
	}

	return ""
}

// releaseTag は、下書きでない Release のうち、タグが commit sha を指すものの名前を返します。ちょうど1つでないか、その
// 名前が版の形でなければ errRelease。どれか1つでもタグの commit を読めなければ、数えられないので落とす。
func releaseTag(r publishedrelease.Runner, sha string) (string, error) {
	tags, err := publishedTags(r)
	if err != nil {
		return "", err
	}
	var hit []string
	for _, tag := range tags {
		got, found, err := r.RemoteRef("refs/tags/" + tag)
		if err != nil {
			return "", xerrors.Join(errRelease, err)
		}
		if !found {
			return "", xerrors.Wrapf(errRelease, "公開済みの Release %q のタグが origin にありません", tag)
		}
		if got == sha {
			hit = append(hit, tag)
		}
	}
	if len(hit) != 1 {
		return "", xerrors.Wrapf(errRelease, "%s を指す公開済みの Release が %d 件です（%s）。ちょうど1件のときだけ公開できます", sha, len(hit), strings.Join(hit, "、"))
	}
	if _, ok := branchdecl.ParseTag(hit[0]); !ok {
		return "", xerrors.Wrapf(errRelease, "Release のタグ %q が版の形（%s）ではありません", hit[0], branchdecl.VersionForm)
	}

	return hit[0], nil
}

// publishedTags は、下書きでない Release のタグの名前を、全ページから返します。
func publishedTags(r publishedrelease.Runner) ([]string, error) {
	repo, err := publishedrelease.ResolveRepo(r.Output)
	if err != nil {
		return nil, xerrors.Join(errRelease, err)
	}
	out, err := r.Output("gh", "api", "--paginate", "repos/"+repo+"/releases?per_page=100", "--jq", ".[] | {tag_name, draft} | @json")
	if err != nil {
		return nil, xerrors.Join(errRelease, err)
	}
	var tags []string
	for line := range strings.Lines(out) {
		var row struct {
			Tag   string `json:"tag_name"`
			Draft *bool  `json:"draft"`
		}
		if err := json.Unmarshal([]byte(line), &row); err != nil || row.Tag == "" || row.Draft == nil {
			return nil, xerrors.Wrapf(errRelease, "Release の一覧の行 %q を読めません", strings.TrimSpace(line))
		}
		if !*row.Draft {
			tags = append(tags, row.Tag)
		}
	}

	return tags, nil
}
