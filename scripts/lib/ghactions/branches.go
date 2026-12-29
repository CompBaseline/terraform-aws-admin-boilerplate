package ghactions

import (
	"net/url"

	"scripts/lib/xerrors"
)

// BranchNames は、リポジトリのブランチの名前をすべて返します。1つのブランチを問うと、無いときも読めないときも 404 になるので、
// 無いことは、この一覧を読み切って言う。応答は件数を持たないので、読み切れたことは、次の頁が無くなるまで読んだことだけで言う。
// 行の無い頁、名前の欠けた行、同じ名前の2回目は [ErrAPI]。
func BranchNames(a API) (map[string]bool, error) {
	c := newPageCursor(a, "/branches?", url.Values{"per_page": {"100"}})
	names := map[string]bool{}
	for u := a.Base + c.path; u != ""; {
		if err := c.admit(u); err != nil {
			return nil, err
		}
		var rows []struct {
			Name string `json:"name"`
		}
		next, err := a.Page(u, &rows)
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			return nil, xerrors.Wrapf(ErrAPI, "%s に、行の無い頁が在ります", c.path)
		}
		for _, r := range rows {
			if r.Name == "" || names[r.Name] {
				return nil, xerrors.Wrapf(ErrAPI, "%s のブランチ %q の記録が欠けているか重なっています", c.path, r.Name)
			}
			names[r.Name] = true
		}
		u = next
	}
	return names, nil
}
