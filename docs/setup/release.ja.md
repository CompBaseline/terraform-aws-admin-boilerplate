> このファイルは `release.md`（正本・英語）の日本語の訳です。直接直さず、正本を直してから合わせます。

# Release 手順書

## 1. 概要

Release のタグを打ち、同じ実行の中で次のリリース線を切って既定のブランチにする。タグの前に、基点のブランチ（`production`）の先頭の commit を固定し、その commit について、管理側の usecase ごとに宣言した必須の検査（`.github/settings/release-checks.json`）を走らせた結果を確かめ、すべて満たしたときに限りタグを打つ（[ADR-0601](../adr/0601-change-delivery-path.md) 決定25）。記録は Release に asset として添え、達否の表を本文に載せる。タグと線の作成を1つの実行にするのは、Release の公開から線の切り替えまでの間に、旧い線へ merge が入る隙間を作らないためである。

| 実施者 | 担当 |
| --- | --- |
| 所有者 | リリースノートの用意、デプロイブランチを揃えること、`make tag-*` の実行、未達の原因の対処 |

エージェントは `make tag-*` と `make tag-line-resume` を起動しない。タグの push、Release の作成、線の作成と既定のブランチの切り替えは取り消しが効かない。

前提:

- 手元の `gh` が、対象のリポジトリへ書き込める利用者として認証されていること。`make tag-*` は workflow を起動し（`gh workflow run`）、Release を作って asset を添える。起動の前に照らすのは、利用者がリポジトリへ書き込めることと管理者であること（`permissions.push` と `permissions.admin`。既定のブランチを変えられるのは管理者だけである）で、token の scope は照らさない。token の権限で起動が拒まれればタグの前に止まり、Release の作成か添付が拒まれれば 5 の手順で足す
- git の `origin` の fetch と push のすべての URL と、`gh` の対象（`GH_REPO` の上書きを含む）が、同じ GitHub のリポジトリであること。違えば、起動の前に止まる
- `gh workflow run` が、起動した run の URL を出すこと。出さなければ、どの run が自分の起動かを決められないので、起動の後に止まる（起動した run は残る）
- 版のリリースノート `.github/release/<版>.md` が、`production` の先頭に在ること（`release-notes` のスキルで作る）
- 手元で Docker が動いていて、pre-push hook が通ること。タグの push は、ほかの push と同じく pre-push hook を起動する（`make tag-*` と `make branch-<種別>` の線の作成は API なので起動しない）。push は10分で打ち切り、hook に掛かる時間もその中に数える。同じ端末のほかの重い作業は hook を遅くするので、始める前に止める
- タグを打つのは1つの端末だけであること。実行の lock と記録は端末の手元に在るので、別の端末の実行からはどちらも見えない
- 手元の作業ツリーに未コミットの変更が無く、手元の `production` に origin に無い commit が無いこと。`make tag-*` は `production` へ切り替え、origin の先頭へ早送りする。変更かそのような commit があれば、切り替えずに止まる
- 既定のブランチがリリース線（`release/vX.Y.Z`）であること。hotfix の線が既定のままなら、閉じてリリース線へ戻してから打つ
- `make tag-*` の開始から既定のブランチの切り替えまで、旧いリリース線への merge を止めること。待つ間に入った commit は新しい線に入らないので、タグの後に見つかると線を切らずに止まる（5 を見よ）

## 2. 6つのデプロイブランチを揃える

drift の検査は、各 env のデプロイブランチの先頭を plan する。記録は、各 root が実際に plan した commit の木が、固定した commit の木と同じときに限り、その root を満たしたとする。そのため、打つ前に6つのデプロイブランチ（`admin`・`security`・`log-archive`・`develop`・`staging`・`production`）の先頭を同じ木に揃える。

昇格する commit を固定する前に、その版のリリースノート（`.github/release/<version>.md`）をリリース線へ merge する。タグは `production` の先頭のノートを読むので、昇格の後に merge したノートには、もう一度の昇格が要る。その merge からタグまでは、線へほかの Pull Request を merge しない。その変更を昇格すれば、版に入るがノートに載らない。昇格しなければ、次の線も切るタグが止まる。直しが要るときは、ノートも合わせて直し、commit の固定からやり直す。

リリース線の同じ commit を、6つの env すべてへ昇格し、昇格の Pull Request がすべて merge されてから打つ。昇格する commit は、その commit の線の検証（`line-gate`）が成功してから固定する。成功の前に同じ線へ次の commit が入ると、前の commit の線の検証の run は取り消され、その commit を head とする昇格の Pull Request は required を満たせなくなる（ADR-0603 決定37）。次の2つの宛先は、さらに条件を満たした昇格だけを受け付ける。条件は [`.github/workflows/README.md`](../../.github/workflows/README.md) が持つ。

- `admin`: `admin` 宛の open な Pull Request が、その昇格1つだけであること。merge の直前に `make promotion-lock-merge-check PR=<番号> HEAD=<SHA>` を打ち、0 のときだけ merge する
- `production`: `develop` か `staging` の後に昇格し、その昇格の apply が identity と workload とも成功していること。merge の直前に `make promotion-order-check PR=<番号> HEAD=<SHA>` を打ち、最後の行が `promotion-order: verdict accept` のときだけ merge する

<!-- remover:begin -->
取り除いた後の木の検査は、push では走らない。昇格の Pull Request を開く前に、昇格する commit に対して起動する。1つの run が6つの env すべてに使える。その run の起動から昇格の Pull Request の merge まで、線へ merge しない。Pull Request の head は線に付いて動き、新しい先頭は自分の成功を持たないからである。

1. その commit が線の先頭に在るうちに `gh workflow run removal-gate.yaml --ref <線>` を打ち、出来た run の SHA がその commit であることを確かめる。先に線が動いていたら、新しい先頭からやり直す
2. `line-gate` とその run の両方の成功を待つ。2つは同時に走る
3. 線がまだその commit に在ることを確かめ、昇格の Pull Request を開く。先に開いていたものは、成功の後にその `deploy-source-check-<env>` を再実行する
4. run が落ちたら、原因を直す Pull Request を線へ merge し、新しい先頭からやり直す。直しを merge の前に確かめるには、作業ブランチを `--ref` に渡して同じ workflow を起動する。その run は昇格には数えない

<!-- remover:end -->
`make tag-*` は起動の前に、6つのデプロイブランチの先頭の木を固定した commit の木と照らし、違うブランチを名指して止まる。

## 3. タグを打つ

| 版の決め方 | コマンド |
| --- | --- |
| パッチ・マイナー・メジャーを上げる | `make tag-patch NEXT=<種別>` / `make tag-minor NEXT=<種別>` / `make tag-major NEXT=<種別>` |
| 版を名指す（タグが無い初回） | `make tag-version VERSION=vX.Y.Z NEXT=<種別>` |

`NEXT` は、打つタグの版から次の線の版をどう上げるか（`patch`・`minor`・`major`）か、線を切らないこと（`none`）を名指す。例えば `make tag-version VERSION=v1.0.0 NEXT=minor` は v1.0.0 を打ち、`release/v1.1.0` を切る。`NEXT` は必須で、コマンドラインの値だけを読む（環境に残った値は読まない）。無いか値が違えば、タグの取得にもリモートの操作にも入る前に止まる。`none` を使うのは、次の線が既に在るとき（hotfix の patch のタグなど）と、既定のブランチがまだリリース線でない最初のタグで、線は後で `make branch-<種別>` で切る。

`make tag-*` は次の順に進む。1〜5 のどこかで止まれば、タグを打たない。

1. origin のタグから版を決める（手元にだけ在るタグは数えない）。最新のタグの Release が公開済みで、そのタグの達成の記録を持つことを確かめ、欠けていれば止まる（下の「前の版が揃っていないとき」）。作業ツリーに変更が無いことを確かめ、`production` を origin の先頭へ早送りし、リリースノートを確かめる。`make tag-patch` などは、最新のタグが既に `production` の先頭に在るときも止まる。同じ版のタグが手元に残っていれば、この実行が作るタグと同じことを確かめる。同じ版の別の実行が無いことを確かめる（`tmp/release/<版>.lock` を作る。10 の確かめまで持つ）。その後に origin のタグを読み直し、最新のタグが変わったか、打つ版が届いていれば止まる
2. git の `origin` と `gh` の対象が同じリポジトリであること（版を決めた直後、1 の GitHub を読む確かめより前に見る）と、利用者がそこへ書き込めて管理者であることを確かめる。`NEXT` が線を切る種別なら、記録の workflow を起動する前に、次の線を切れること（6 の確かめを、固定する前の `production` の先頭について）も確かめる
3. `production` の先頭の commit と木を固定し、6つのデプロイブランチの先頭の木を照らす。宣言と対象とノートは、作業ツリーでなく、固定した commit の木から読む（`git archive` で取り出し、`git ls-tree` の通常のファイルと path と中身を照らす）
4. scheduled-verify を `production` で、drift を既定のブランチ（リリース線）で起動し、`gh` が返した run を、workflow・event・ref（scheduled-verify は commit も）を照らしてから完了まで待つ。scheduled-verify の所要は約10〜20分。drift は多くが10分未満だが、job が runner を待つと1時間近く掛かることがある。run ごとに、待ち始めから90分以上経った照会でまだ完了していなければ止まる
5. scheduled-verify の job と、対象の単位ごとの結果の artifact と、drift の記録の artifact を集め、宣言と突き合わせる。記録と表を `tmp/release/<版>/` に書く。未達なら止まる
6. `NEXT` が線を切る種別なら、次の線を切れることを確かめる。既定のブランチがリリース線で、予定の線より古いこと、旧い線に固定した commit から辿れない commit（未昇格の commit）が無いこと、予定の線が origin に無いこと。どれかが満たされなければタグを打たずに止まる
7. `production` の先頭が固定した commit から動いていないことと、打つ版を除いた origin の最新のタグが 1 から変わっていないことを確かめ、その commit に手元でタグを作り、そのタグだけを push し、origin を読んで届いたことを確かめる。コマンドが失敗しても push は届いていることがあるので、origin の状態で決める。在れば 8 へ進む。無いか、origin を読めなければ、手元のタグを残して止まる。どちらのときも同じコマンドを打ち直す（origin にタグが無い間は、`make tag-patch` などでも次の版へ進まない）。push が遅れて届いていれば、その実行は止まって `make tag-resume` を名指す。次の実行は、残った手元のタグを作り直さずに使う。残ったタグが、その実行の作るタグと違えば（別の commit、別の本文、別の名前で作ったタグ、annotated でないタグ）、止まって `git tag -d` のコマンドを出す。何を指しているかを読んでから消す。署名は比べないので、タグに署名する端末（`tag.gpgSign`）でも、残ったタグを使う
8. ノートの後に達否の表を連ねた本文で Release を作り、記録（`release-record.json`）を添え、読み戻して判定した記録と同じことを確かめる。ここで止まったときは、push したタグが残る（5 の手順で足す）
9. `NEXT` が線を切る種別なら、6 の確かめを、基点の先頭が固定した commit のままであることと合わせてもう一度行い、固定した commit が origin の `production` の先頭であることを GitHub の compare の API で確かめ、固定した commit を指す次の線を GitHub の refs の API で作り（既に在れば失敗する作成で、手元のブランチを作らない）、既定のブランチをその線へ切り替える。作成が「既に在る」で失敗したときは、その線の先頭を読み、固定した commit と同じなら作成済みとして進み、違えば止まる。線を作った後は、切り替えまで確かめ直さずに進む（どこかの段が失敗すれば、そこで止まる）
10. 既定のブランチと、origin の線の先頭を読み直し、予定の線と固定した commit であることを確かめる。違えば、期待と実際を出して止まる（自動では戻さない）。手元の checkout は `production` のままになる。最後の出力が、新しい線へ移るコマンド（`git fetch origin`、続けて `git switch <線>`）を名指す

**前の版が揃っていないとき。** 最新のタグに Release が無いか、Release が draft か、記録が添えられていないか、添えた記録がそのタグの達成の記録でなければ、`make tag-*` は手元のブランチを切り替える前に止まり、版・足りないもの・次に打つコマンドを出す。次の順に進める。

1. `make tag-resume VERSION=<その版>` を打つ（5）。draft なら、公開するか消すかを先に決める。使えない記録なら、Release から消すかを先に決める（`tag-resume` は添えてある記録を置き換えない）
2. それでは揃えられないとき（手元の記録が失われたときなど）だけ、その版を揃えないまま、`make tag-version VERSION=<打つ版> NEXT=<種別> ABANDON=<その版>` で進む。`make tag-version` は人が打つコマンドで、`ABANDON` の値も人が決める

`ABANDON` が飛ばすのは、前の版が揃っていることの確かめだけである。ほかの確かめはすべて通常どおり行う。最新のタグを名指し、実際に欠けがあるときだけ受け付け、コマンドラインの値だけを読む。実行は、諦めた版と足りないものを終わりにもう一度出す。新しい版の記録には載らないので、読み手に要るならリリースノートに書く。

線の作成は、その線の `line-gate.yaml` を起動する（API で作った ref も push の workflow を起こす。`docs/setup/bootstrap.md` の 0-3 と同じ）。新しい線から昇格するのは、その最初の `line-gate` が成功してからにする。
2節の取り除きの検証も、昇格する commit に対して改めて起動する。 <!-- remover:line -->

<!-- sonarcloud:begin -->
線を切ったら、新しい線へ最初の Pull Request を merge する前に、SonarCloud の main branch を新しい線の名前へ改名し、改名の後に新しい線の解析を `workflow_dispatch` で起動する。

- `sonarcloud-branch.yaml` の push による自動の解析は、GitHub の既定のブランチへの push が対象である。線の作成の push は、既定のブランチが切り替わる前の event なので解析しない。そのため、改名の後の最初の解析は手で起動する。
- 既定のブランチが新しい線へ切り替わった後、改名の前に新しい線へ push すると、その解析は main でない branch として扱われるか、plan によっては受け付けられないおそれがある。改名を先に済ませる。

手順は次のとおり。

1. 既定のブランチが新しい線へ切り替わったことを確かめてから、プロジェクトの key と新しい線を変数に置く。

   ```sh
   SONAR_PROJECT_KEY=$(sed -n 's/^sonar\.projectKey=//p' sonar-project.properties)
   NEW_LINE=$(gh repo view --json defaultBranchRef --jq .defaultBranchRef.name)
   ```

2. main branch を改名する。SonarCloud のプロジェクトの Administration > Branches で行うか、プロジェクトを管理できる利用者の token（`SONAR_USER_TOKEN`）で次を打つ。

   ```sh
   curl -sS --fail-with-body -X POST https://sonarcloud.io/api/project_branches/rename \
     -H "Authorization: Bearer $SONAR_USER_TOKEN" \
     --data-urlencode "project=$SONAR_PROJECT_KEY" \
     --data-urlencode "name=$NEW_LINE"
   ```

3. 一覧を読み、新しい線の `isMain` が `true` であることを確かめる。`true` でなければ、4 へ進まない。

   ```sh
   curl -sS --fail-with-body --get https://sonarcloud.io/api/project_branches/list --data-urlencode "project=$SONAR_PROJECT_KEY"
   ```

4. 新しい線の解析を起動する。run が成功し、3 の一覧の `analysisDate` が新しくなったことを確かめる。

   ```sh
   gh workflow run sonarcloud-branch.yaml --ref "$NEW_LINE"
   ```

<!-- sonarcloud:end -->

前の実行が異常終了して `tmp/release/<版>.lock`が残ったときは、ほかの実行が無いことを確かめてから消す。`tmp/release/<版>/` に `.atomicwrite.tmp` で終わるファイルが残っていれば、同じ時に消す。在る間は、同じファイルを書く実行が止まる。

## 4. 未達のとき

`tmp/release/<版>/table.unmet.md` の「未達の理由」と、`tmp/release/<版>/release-record.unmet.json` の各行の `reason` を読む。別のファイルなので、未達の実行は、`make tag-resume` に要る達成の記録を上書きしない。

| 理由 | 対処 |
| --- | --- |
| job が success でない（結果を Pull Request へ書くだけの job は `skipped` でもよい）、単位が `failure`・`not-run` | scheduled-verify の run のログを読み、原因を直す。直した commit を昇格してから打ち直す |
| 単位の結果・artifact が無い | 固定した commit の木に、単位の結果を上げる terraform-gates の workflow が入っているかを確かめる |
| drift の木が違う | 2 の手順でデプロイブランチを揃えてから打ち直す |
| drift の判定が `drift`・`inconclusive`・`failed` | drift の run のログを読む。`inconclusive`（apply と重なった）なら、apply が終わってから打ち直す |
| 起動の出力から run を決められない、run が起動と合わない | `gh` の版と、`gh workflow run` が run の URL を出すかを確かめ、打ち直す |
| run の attempt が1でない | 待つ間に run が再実行された。再実行の attempt は前の attempt の成功した job の結果を引き継ぐので、記録に使わない。打ち直す |

打ち直しは同じ `make tag-*` で行う。記録はそのたびに作り直す。6 で止まったときも、原因を直してから同じコマンドで打ち直す（タグはまだ無い）。

## 5. タグの後に止まったとき

タグを push した後に Release の作成か asset の添付が失敗したら、`make tag-resume VERSION=vX.Y.Z` で欠けを足す。手元の `tmp/release/<版>/release-record.json` が、その版の、タグの commit と木に結びつき、run が最初の attempt で、すべての行が達成の記録でなければ、何もせずに止まる。記録の行が宣言の求めるすべての行かは、記録を作った判定が確かめたもので、再開では照らし直さない。Release を名指しで取得し、無ければ、タグの commit のノートと、その記録から作り直した表で作る。draft なら、公開するか消すかを人が決めるので止まる。asset が無ければ添え、在れば置き換えずに読み戻して記録と照らす。タグは打ち直さない。`tag-resume` は線を切らない。Release と asset が揃った後、線は下の `make tag-line-resume` で切る。

**Release の公開の後に、線の段だけが止まったとき**は、`make tag-line-resume VERSION=vX.Y.Z NEXT=<種別>` で欠けた段を足す。止まったときの出力が、打つべきコマンドを名指す。`make tag-*` を打ち直さない —— `production` の先頭がタグの commit の間は `make tag-patch` などは止まるが、動いた後は次の版のタグへ進む。

`tag-line-resume` は手元の記録を使わない。origin のタグの commit と、Release（draft でないこと）の記録の asset を照らし、書き込みの前に利用者が書き込めて管理者であることを確かめ、`NEXT` から予定の線を決めて、origin の状態から欠けた段を決める。`make tag-*` と同じく、作業ツリーに変更があれば止まり、走る間は `tmp/release/<版>.lock` を持つ。

| origin の状態 | すること |
| --- | --- |
| 予定の線が無く、基点の先頭がタグの commit で、未昇格の commit が無い | 線を作り、既定のブランチを切り替え、読み直す |
| 予定の線がタグの commit で、既定のブランチが予定より古いリリース線 | 既定のブランチを切り替え、読み直す。基点が動いていても切り替える。旧い線にタグの commit から辿れない commit があれば、件数と commit を出す（新しい線へ Pull Request で運ぶ） |
| 予定の線がタグの commit で、既定のブランチがその線 | 読み直すだけ |
| 予定の線が無く、既定のブランチが予定より新しいリリース線でなく、基点が動いたか未昇格の commit がある | 止まる（下の `make branch-<種別>` の道） |
| 予定の線が在り、先頭がタグの commit と違う | 止まる。期待と実際の commit を出す。同じ名前の線は `make branch-*` でも作れないので、どうするかは人が決める |
| 予定の線が無く、既定のブランチがリリース線でない | 止まる（下の `make branch-<種別>` の道） |
| 予定の線が無く、既定のブランチが予定の線より新しいリリース線 | 止まる。どうするかは人が決める |
| 予定の線がタグの commit で、既定のブランチがリリース線でないか、予定の線より新しい | 止まる。どうするかは人が決める |

**タグの後に基点か旧い線が動いて止まったとき**（出力が `make branch-<種別>` を名指す）は、タグの commit からは線を切れない。旧い線の commit を昇格して6つのデプロイブランチを揃えたうえで、`make branch-<種別>` で基点の先頭から線を切る（`branch-*` は origin の最新のタグ、つまり打ったばかりのタグから次の版を決める）。

`make branch-<種別>` は、`make tag-*` と同じ API で、commit が origin の基点の先頭であることを同じく確かめてから線を作る。**途中で止まったら、同じコマンドを打ち直す。** 別のタグを打つ前に打ち直す。線の版は最新のタグから数えるので、新しいタグの後では、同じコマンドが別の線を名指す。線が既に基点の先頭に在れば、既定のブランチの切り替えへ進み、切り替えも済んでいれば読み直すだけにする。線が別の commit に在るとき（間に基点が動いた。どうするかは人が決める）と、既定のブランチが同じ役割のより新しい線のときは止まる。

## 6. 記録が示さないこと

- 記録は、固定した commit の木の実環境への apply の成功を示さない。apply の結果は、各 env の apply の run で確かめる
- drift の行の達成は、plan の時点で差が無いことだけを示す。drift の plan は Policy を掛けないので、Policy の結果は tf-policy の行（mock の plan）による
- 記録が読むのは、`make tag-*` が起動した scheduled-verify と drift の run だけである。定期の run や Pull Request の run の結果は読まない

<!-- sample:begin -->
## 7. 構成図を公開する

`.github/workflows/portal.yaml` が、構成図のページを作り、GitHub Pages へ公開する（[ADR-0704](../adr/0704-architecture-portal.md)）。自動では起動しない。

| 行う人 | 担うこと |
| --- | --- |
| 所有者 | Pages を1度だけ有効にし、リリースごとに公開を起動する |

**最初の公開の前に1度だけ**: `make setup-environments-apply` で environment `github-pages` を宣言から作り、`make repo-settings-drift` でずれが無いことを確かめる。その後で、リポジトリの Settings > Pages の出どころを「GitHub Actions」にする。逆の順では、GitHub が保護の無い environment を作りうる。

有効にした後に、もう一度 `make repo-settings-drift` を打つ。有効にすると、`github-pages` にブランチのパターンが足されることがある。`github-pages` に宣言に無いブランチのパターンが出たら、`make setup-environments-apply` で外し、ずれが消えたことを確かめる。

リリースごとに:

1. `production` への昇格の後、タグの前に、確認用の起動をし、artifact `portal-preview` のページを見る。

   ```sh
   gh workflow run portal.yaml --ref production
   ```

2. `make tag-*` が終わった後、`production` への次の昇格の前に、公開する。

   ```sh
   gh workflow run portal.yaml --ref production -f publish=true
   ```

- 版を公開できるのは、`production` の先頭がそのタグの commit である間だけである。次の昇格が入ると、その版はもう公開できない。次のリリースを待つ。タグそのものを指した起動は、environment が拒む
- 公開が失敗したら、同じコマンドで新しく起動する。失敗した run の再実行では公開しない
- 公開をやめるときは、先に Settings > Pages で公開を取り下げ、その後で environment `github-pages` を消す。見本の取り除きが消すのはこのリポジトリのファイルだけで、公開済みのページと environment は、こうして消すまで残る

<!-- sample:end -->
