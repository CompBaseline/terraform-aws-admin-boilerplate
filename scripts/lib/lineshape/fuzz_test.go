package lineshape

import (
	"testing"

	"scripts/lib/xerrors"
)

func FuzzEntries(f *testing.F) {
	for _, s := range []string{
		"",
		"\x00",
		"100644 blob aa\t" + gatePath + "\x00",
		"100644 blob aa\t" + gatePath + "\x00\x00",
		"100644 blob aa\tx\x00120000 blob bb\t" + gatePath + "\x00",
		"100644 blob aa\tx\x00blob\t" + gatePath + "\x00",
		"100755 blob aa\ta\tb\x00",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, listing string) {
		blobs, _, err := entries(listing)
		if err != nil {
			if !xerrors.Is(err, ErrRead) || blobs != nil {
				t.Fatalf("読めない一覧の返り値: blobs=%v err=%v", blobs, err)
			}
			return
		}
		for name, oid := range blobs {
			if oid == "" {
				t.Fatalf("%s の blob が空です", name)
			}
		}
	})
}
