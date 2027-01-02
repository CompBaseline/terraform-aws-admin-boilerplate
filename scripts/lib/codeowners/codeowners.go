// Package codeowners は CODEOWNERS から単独の個人の所有者を読みます。
package codeowners

import (
	"bufio"
	"io"
	"regexp"
	"strings"

	"scripts/lib/xerrors"
)

// Path はこのリポジトリが使う CODEOWNERS のパスです。
const Path = ".github/CODEOWNERS"

var ownerToken = regexp.MustCompile(`^@([A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?)$`)

// SoleUser は CODEOWNERS のすべての規則が同じ1人の個人を指すとき、その login を返します。
func SoleUser(r io.Reader) (string, error) {
	owners := map[string]bool{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if len(fields) < 2 {
			return "", xerrors.Newf("所有者の無い行があります: %q", sc.Text())
		}
		for _, o := range fields[1:] {
			m := ownerToken.FindStringSubmatch(o)
			if m == nil {
				return "", xerrors.Newf("個人の所有者でない欄 %q があります", o)
			}
			owners[m[1]] = true
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	if len(owners) != 1 {
		return "", xerrors.Newf("所有者が1人ではありません（%d 人）", len(owners))
	}
	for o := range owners {
		return o, nil
	}
	return "", nil
}
