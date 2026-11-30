# jsonfile チェック 設定ガイド

`jsonfile` は、バッチ処理などが書き出した JSON ファイルを読み込み、

- 内容に応じて **status**（`ok` / `warn` / `error`）を決め、
- サーバに送る **message / labels / metrics** を整形する

チェックです。外部コマンドは実行しません。

このページの例はすべて [examples/jsonfile/](../examples/jsonfile/) に実行できる形で置いてあり、載せている結果は実際の出力です。

## 目次

1. [試し方](#1-試し方)
2. [サンプル JSON](#2-サンプル-json)
3. [全体像（実用例）](#3-全体像実用例)
4. [options 一覧](#4-options-一覧)
5. [キー（値の場所）の指定](#5-キー値の場所の指定)
6. [ルールと status](#6-ルールと-status)
7. [条件（when）](#7-条件when)
8. [メトリクス](#8-メトリクス)
9. [テンプレート（message / labels）](#9-テンプレートmessage--labels)
10. [ファイルのエラーと鮮度（max_age）](#10-ファイルのエラーと鮮度max_age)
11. [設定ミスの検出](#11-設定ミスの検出)
12. [レシピ集](#12-レシピ集)

---

## 1. 試し方

`--checks <checks.yaml> <チェック名>` で実行すると、**サーバに送信せず**結果を表示します。設定を書いたら、まずこれで確認してください。

```bash
# リポジトリのルートで
go build -o ops-worker .
./ops-worker --checks examples/jsonfile/checks.yaml nightly-backup

# 本番の設定を確認する場合
ops-worker --checks /etc/ops-worker/checks.yaml nightly-backup
```

設定に誤りがあれば、ここでエラーとして表示されます（[11. 設定ミスの検出](#11-設定ミスの検出)）。

---

## 2. サンプル JSON

以降の例はすべて、夜間バックアップジョブが書き出した結果ファイル（[sample.json](../examples/jsonfile/sample.json)）に対するものです。

```json
{
  "title": "Nightly Backup",
  "start": "2026-11-28 02:00:05",
  "finish": "2026-11-28 02:14:51",
  "success": true,
  "log": [
    "Scan: Num of scanned files (48210), Num of changed files (1537)",
    "Cleanup: Num of expired snapshots (3), Num of removed files (0)",
    "Transfer: Num of transferred files (1530)",
    "Transfer: Skipped (permission denied): /srv/share/hr/payroll.xlsx",
    "Transfer: Skipped (file locked): /srv/db/app.sqlite, /srv/db/app.sqlite-wal, /srv/db/app.sqlite-shm, /srv/mail/queue.db, /srv/mail/queue.db-journal, /var/lib/redis/dump.rdb",
    "Store: Catalog (Update: 1, Insert: 36)",
    "Store: Index (Update: 136, Insert: 0)"
  ]
}
```

ジョブとしては成功（`success: true`）していますが、一部のファイルがスキップされています（`Skipped` の行）。

失敗時の例として [sample-failed.json](../examples/jsonfile/sample-failed.json) もあります。こちらは `success` が `false` で、`Skipped` が3行あり、最後の行が `Store: Error: destination disk is full` です。

---

## 3. 全体像（実用例）

やりたいこと:

- 正常の条件（ok-rules）: `success` が `true` で、ログに `Error` がないこと。満たさなければ **error**
- 警告（warn-rules）: ログに `Skipped` があれば **warn**
- 異常（error-rules）: 変更ファイルが 10000 件以上なら **error**
- 複数当てはまれば重い方の status とし、メッセージはすべて出す

```yaml
checks:
  - name: nightly-backup
    type: jsonfile
    schedule: "*/10 * * * *"
    options:
      path: /var/lib/backup/result.json
      max_age: 90000                      # 25時間更新がなければ error（任意）
      message: '{{.title}} completed ({{.start}} - {{.finish}})'   # どのルールにも当てはまらないときのメッセージ
      labels:
        title: '{{.title}}'
        finished_at: '{{.finish}}'
      metrics:
        - name: scanned_files
          key: log
          regex: 'Num of scanned files \((\d+)\)'
          unit: count
        - name: changed_files
          key: log
          regex: 'Num of changed files \((\d+)\)'
          unit: count
        - name: transferred_files
          key: log
          regex: 'Num of transferred files \((\d+)\)'
          unit: count
      ok-rules:
        - when:                # success が true であること
            key: success
            equals: true
          message: '{{.title}} failed: {{last .log}}'
        - when:                # ログに Error がないこと（message なし → 条件と実際の値を表示）
            not:
              key: log
              matches: 'Error'
      warn-rules:
        - when:                # スキップしたファイルがある
            key: log
            matches: 'Skipped'
          message: |-
            {{.title}}: skipped x{{len (grep "Skipped" .log)}}
            {{- range grep "Skipped" .log}}
            - {{replace "^Transfer: Skipped " "" .}}
            {{- end}}
      error-rules:
        - when:                # 変更ファイルが多すぎる
            metric: changed_files
            gte: 10000
          message: 'Too many changed files: {{capture `Num of changed files \((\d+)\)` .log}}'
```

**sample.json の結果**（ok-rules はすべて満たし、warn-rules だけが当てはまる）:

```json
{
  "name": "nightly-backup",
  "type": "jsonfile",
  "status": "warn",
  "message": "Nightly Backup: skipped x2\n- (permission denied): /srv/share/hr/payroll.xlsx\n- (file locked): /srv/db/app.sqlite, ...",
  "metrics": [
    { "name": "scanned_files",     "value": 48210, "unit": "count" },
    { "name": "changed_files",     "value": 1537,  "unit": "count" },
    { "name": "transferred_files", "value": 1530,  "unit": "count" }
  ],
  "labels": {
    "finished_at": "2026-11-28 02:14:51",
    "path": "/var/lib/backup/result.json",
    "title": "Nightly Backup"
  }
}
```

message を改行どおりに表示すると次のとおりです。

```
Nightly Backup: skipped x2
- (permission denied): /srv/share/hr/payroll.xlsx
- (file locked): /srv/db/app.sqlite, /srv/db/app.sqlite-wal, /srv/db/app.sqlite-shm, /srv/mail/queue.db, /srv/mail/queue.db-journal, /var/lib/redis/dump.rdb
```

**sample-failed.json の結果**（ok-rules を2つとも満たさず、warn-rules にも当てはまる → status は `error`、message はすべて）:

```
status: error

Nightly Backup failed: Store: Error: destination disk is full
ok-rules[1] not met: not(log matches /Error/)
Nightly Backup: skipped x3
- (permission denied): /srv/share/hr/payroll.xlsx
- (file locked): /srv/db/app.sqlite, /srv/db/app.sqlite-wal
- (path too long): /srv/share/projects/2026/archive/report_final_v2.docx
```

処理の流れ:

1. `path` のファイルを読む（`max_age` を超えて古い、読めない、JSON でない → `error`）
2. `metrics` を抽出する
3. `ok-rules` / `warn-rules` / `error-rules` を**すべて**評価し、status と message を決める
4. `labels` を作る（`path` は自動で付く）

---

## 4. options 一覧

| キー | 必須 | 説明 |
|---|---|---|
| `path` | ○ | 読み込む JSON ファイル |
| `max_age` | | 秒。ファイルの更新時刻がこれより古ければ `error`。省略するとチェックしない |
| `ok-rules` | | すべて満たせば ok、満たさないものがあれば error になるルールのリスト（[6](#6-ルールと-status)） |
| `warn-rules` | | どれか1つでも当てはまれば warn になるルールのリスト |
| `error-rules` | | どれか1つでも当てはまれば error になるルールのリスト |
| `*-rules[].when` | ○ | 条件（[7](#7-条件when)） |
| `*-rules[].message` | | メッセージ（テンプレート）。ok-rules は満たさなかったとき、warn-rules / error-rules は当てはまったときに出す |
| `message` | | どのルールからもメッセージが出なかったとき（正常時など）のメッセージ（テンプレート） |
| `message_separator` | | 複数のメッセージをつなぐ文字。既定は改行 |
| `message_format` | | `markdown` にすると、メッセージで出力したオブジェクト・配列を Markdown にする（[9.10](#910-markdown-で出力するmessage_format)）。既定は `text` |
| `labels` | | ラベル名 → テンプレート。`path` は自動で付く |
| `metrics` | | 抽出するメトリクスのリスト（[8](#8-メトリクス)） |
| `metrics[].name` | ○ | メトリクス名 |
| `metrics[].key` | ○ | 値の場所（[5](#5-キー値の場所の指定)） |
| `metrics[].regex` | | 文字列から数値を取り出す正規表現 |
| `metrics[].unit` | | 単位（`count`, `percent`, `bool` など。自由） |
| `metrics[].group` | | 表示上のグループ名。OpsBoard で同じグループのメトリクスを見出しの下にまとめて表示する（[8.1](#81-グループgroup)） |

---

## 5. キー（値の場所）の指定

`key` には JSON の中の場所を `.` 区切りで書きます。配列は番号（0 始まり）で、負の番号は後ろから数えます。

| key | サンプルでの値 |
|---|---|
| `title` | `"Nightly Backup"` |
| `success` | `true` |
| `log` | 配列全体（7行） |
| `log.0` | `"Scan: Num of scanned files (48210), Num of changed files (1537)"` |
| `log.2` | `"Transfer: Num of transferred files (1530)"` |
| `log.-1` | `"Store: Index (Update: 136, Insert: 0)"`（最後の要素） |
| `error` | （存在しない） |

入れ子のオブジェクトは `result.summary.count` のように続けて書きます。キー名に `.` を含むものは指定できません。

> **`log` と `.log` の違い**
> `when` の `key` と `metrics` の `key` では先頭に `.` を**付けません**（`key: log`）。
> テンプレート（`message` / `labels`）では先頭に `.` を**付けます**（`{{.log}}`）。

---

## 6. ルールと status

status は3種類のルールのリストで決めます。どのリストも省略できます。

```yaml
ok-rules:                  # 正常であるための条件。すべて満たせば ok、満たさないものがあれば error
  - when: {key: success, equals: true}
    message: '...'         # 満たさなかったときのメッセージ（任意）
warn-rules:                # 警告のパターン。どれか1つでも当てはまれば warn
  - when: {key: log, matches: 'Skipped'}
    message: '...'         # 当てはまったときのメッセージ（任意）
error-rules:               # 異常のパターン。どれか1つでも当てはまれば error
  - when: {metric: changed_files, gte: 10000}
    message: '...'         # 当てはまったときのメッセージ（任意）
```

| リスト | status | message が出るとき |
|---|---|---|
| `ok-rules` | 1つでも満たさなければ `error` | 満たさなかったとき。`message` がなければ条件と実際の値を自動で表示（[6.1](#61-ok-rules-を満たさなかったときの表示)） |
| `warn-rules` | 1つでも当てはまれば `warn` | 当てはまったとき |
| `error-rules` | 1つでも当てはまれば `error` | 当てはまったとき |

- 各ルールは `when`（条件、必須）と `message`（任意）を持ちます。
- 全体の status は重い方になります（`ok` < `warn` < `error`）。ok-rules をすべて満たし、warn-rules / error-rules に何も当てはまらなければ `ok` です。
- message は、**ok-rules で満たさなかったもの → error-rules で当てはまったもの → warn-rules で当てはまったもの** の順に、すべてを `message_separator`（既定は改行）でつなぎます。各リストの中は書いた順です。
- warn-rules / error-rules で `message` のないルールは、status にだけ影響します。
- どのルールからもメッセージが出なければ（正常時など）、トップレベルの `message` を使います。

区切り文字を変えるには:

```yaml
message_separator: ' / '     # 1行にまとめたいとき
```

### 6.1 ok-rules を満たさなかったときの表示

`message` を書かなかった ok-rules を満たさないと、`ok-rules[番号] not met: 条件 (actual: 実際の値)` と表示されます。番号は ok-rules の中の位置（0 始まり）です。

`demo-ok-rules` の例:

```yaml
ok-rules:
  - when: {key: success, equals: true}                 # 満たす → 何も出ない
  - when: {key: title, equals: Weekly Backup}          # 満たさない
  - when: {key: host, exists: true}                    # 満たさない（キーがない）
  - when: {metric: changed_files, lt: 1000}            # 満たさない
  - when: {not: {key: log, matches: 'Skipped'}}        # 満たさない
  - when: {key: success, equals: true}                 # message があればそれを表示
    message: 'never shown (this rule is met)'
  - when: {key: log, matches: 'Catalog \(Update: \d+, Insert: 0\)'}
    message: 'Catalog was updated: {{grep "^Store: Catalog" .log | join ""}}'
```

結果（status は `error`）:

```
ok-rules[1] not met: title == "Weekly Backup" (actual: "Nightly Backup")
ok-rules[2] not met: host exists (actual: missing)
ok-rules[3] not met: metric:changed_files < 1000 (actual: 1537)
ok-rules[4] not met: not(log matches /Skipped/)
Catalog was updated: Store: Catalog (Update: 1, Insert: 36)
```

条件の表し方:

| 条件 | 表示 |
|---|---|
| `{key: success, equals: true}` | `success == true` |
| `{key: s, not_equals: x}` | `s != "x"` |
| `{key: host, exists: true}` / `exists: false` | `host exists` / `host does not exist` |
| `{key: arr, contains: c}` | `arr contains "c"` |
| `{key: log, matches: 'Skipped'}` | `log matches /Skipped/` |
| `{key: n, gt: 5, lte: 10}` | `n > 5 and <= 10` |
| `{metric: changed_files, lt: 1000}` | `metric:changed_files < 1000` |
| `all` / `any` / `not` | `all(…, …)` / `any(…, …)` / `not(…)` |

実際の値（`actual`）は、文字列・数値・true/false・null と、キーがない場合（`missing`）に表示します。配列やオブジェクトは長くなるので表示しません。

### 6.2 実用例での動き

[3 の実用例](#3-全体像実用例)の場合（ログに `Error` はなく、変更ファイルは 10000 件未満とします）:

| success | Skipped | status | message |
|---|---|---|---|
| `true` | なし | `ok` | トップレベルの `message` |
| `true` | あり | `warn` | warn-rules のメッセージ |
| `false` | なし | `error` | ok-rules のメッセージ |
| `false` | あり | `error` | ok-rules のメッセージ + warn-rules のメッセージ |

### 6.3 ok-rules と error-rules の使い分け

同じ判定はどちらでも書けます。

```yaml
ok-rules:
  - when: {key: success, equals: true}        # success が true であること
error-rules:
  - when: {key: success, not_equals: true}    # success が true でないこと（上と同じ判定）
```

- **ok-rules**: 「正常ならこうなっているはず」という条件を並べるとき。満たさなかった条件が自動で表示されるので、`message` を書かなくても原因がわかります。
- **error-rules**: 「こうなっていたら異常」というパターンを並べるとき。

> 数値のしきい値で warn と error を分けるときは、範囲が重ならないように書きます。重なっていると両方のメッセージが出ます（[レシピ](#しきい値で-warn-と-error-を分ける)）。

---

## 7. 条件（when）

条件は次の形で書きます。

```yaml
when:
  key: <値の場所>          # または metric: <メトリクス名>
  <演算子>: <値>           # 1つ以上。複数書くと「すべて満たす」
```

- `key`（JSON の値）か `metric`（[8](#8-メトリクス) で取り出した数値）の**どちらか一方**を指定します。
- 存在しないキーは `null` として扱います。

### 7.1 演算子一覧

結果は sample.json に対するものです（✅ = 当てはまる、— = 当てはまらない）。`changed_files`（1537）と `catalog_insert`（36）は [8](#8-メトリクス) の方法でログから取り出したメトリクスです。

| 演算子 | 例 | 結果 | 説明 |
|---|---|---|---|
| `exists` | `{key: success, exists: true}` | ✅ | キーがある |
| | `{key: error, exists: false}` | ✅ | キーがない |
| `equals` | `{key: success, equals: true}` | ✅ | 値が等しい（文字列・数値・true/false・null） |
| | `{key: title, equals: Nightly Backup}` | ✅ | |
| `not_equals` | `{key: success, not_equals: true}` | — | 値が等しくない |
| | `{key: error, not_equals: true}` | ✅ | キーがない場合も「等しくない」になる |
| `contains` | `{key: log, contains: 'Transfer: Num of transferred files (1530)'}` | ✅ | 配列: その値と**完全に一致する**要素がある |
| | `{key: log, contains: transferred}` | — | 配列では部分一致しない → `matches` を使う |
| | `{key: title, contains: Backup}` | ✅ | 文字列: 部分一致 |
| `matches` | `{key: log, matches: 'Skipped'}` | ✅ | 正規表現。配列は**どれか1つ**の要素が一致すれば当てはまる |
| | `{key: log, matches: '(?i)SKIPPED'}` | ✅ | `(?i)` で大文字小文字を区別しない |
| | `{key: log, matches: 'Insert: [1-9]'}` | ✅ | 「Insert が 1 以上」の行がある（Catalog の 36） |
| | `{key: log.-1, matches: 'Insert: [1-9]'}` | — | 最後の行だけを見る（Insert: 0） |
| | `{key: title, matches: '^Nightly'}` | ✅ | `^` で先頭一致 |
| `gt` `gte` `lt` `lte` | `{metric: changed_files, gte: 1000}` | ✅ | 数値比較（>, >=, <, <=）。1537 >= 1000 |
| | `{metric: changed_files, lt: 100}` | — | 1537 < 100 ではない |
| | `{metric: catalog_insert, gt: 0, lte: 100}` | ✅ | 複数書くと範囲指定（0 < 36 <= 100） |

数値比較は、数値のキー、数字だけの文字列（`"42"`）、`metric` に使えます。ログの中の数字と比べたいときは、[メトリクス](#8-メトリクス)で取り出してから `metric:` で比べます。

### 7.2 組み合わせ（all / any / not）

| 書き方 | 意味 | 例 | 結果 |
|---|---|---|---|
| `all: [...]` | すべて満たす（AND） | `{all: [{key: success, equals: true}, {key: log, matches: 'Skipped'}]}` | ✅ |
| `any: [...]` | どれか満たす（OR） | `{any: [{key: success, equals: false}, {metric: changed_files, lt: 100}]}` | — |
| `not: {...}` | 満たさない | `{not: {key: log, matches: 'Skipped'}}` | — |

入れ子にもできます。複数行で書くと次のようになります。

```yaml
when:
  all:
    - key: success
      equals: true
    - any:
        - key: log
          matches: 'Skipped'
        - metric: changed_files
          gte: 10000
```

### 7.3 正規表現の書き方

`matches` と `metrics[].regex` は Go の正規表現（RE2）です。

| 書き方 | 意味 |
|---|---|
| `Skipped` | どこかに含まれていれば一致（部分一致） |
| `^Store:` / `Insert: 0\)$` | 先頭 / 末尾で一致 |
| `\(` `\)` `\.` | `(` `)` `.` という文字そのもの |
| `\d+` | 数字の並び |
| `(\d+)` | 数字の並びを取り出す（メトリクスや `capture` で使う） |
| `(file locked\|disk full)` | どちらか |
| `(?i)skipped` | 大文字小文字を区別しない |

先読み（`(?!...)`）や後方参照は使えません。

> **正規表現は必ずシングルクォート `'...'` で囲んでください。**
> ダブルクォートの中では YAML が `\` を解釈してしまい、`matches: "Num of changed files \((\d+)\)"` は
> `yaml: line N: found unknown escape character` というエラーになって、**checks.yaml 全体が読み込めなくなります**。

### 7.4 デモ

[examples/jsonfile/checks.yaml](../examples/jsonfile/checks.yaml) の `demo-conditions` は 7.1 の条件を warn-rules に並べたものです。当てはまったルールのメッセージだけが出力されます。

```bash
./ops-worker --checks examples/jsonfile/checks.yaml demo-conditions
```

```
exists: success
exists false: error
equals: success == true
equals: title
contains: log has the line
contains: title has "Backup"
matches: Skipped
gte: changed_files >= 1000
all: success and skipped
```

---

## 8. メトリクス

JSON から数値を取り出して `metrics` として送ります。取り出した値は条件でも `metric: <名前>` として使えます。

| 値の種類 | `regex` なし | `regex` あり |
|---|---|---|
| 数値 | その値 | — |
| `true` / `false` | 1 / 0 | — |
| 文字列 | 数字だけなら数値に、それ以外は取れない | 一致した部分の `( )` の中（`( )` がなければ一致した部分全体）を数値に |
| 配列 | 要素の数 | 先頭から順に探し、最初に一致した要素から取り出す |

取り出せなかったメトリクスは送信されません（エラーにはなりません）。

`demo-metrics` の例と結果:

```yaml
metrics:
  - name: scanned_files            # 配列から一致する行を探し、( ) の中を取り出す
    key: log
    regex: 'Num of scanned files \((\d+)\)'
    unit: count                    # → 48210
  - name: catalog_insert
    key: log
    regex: 'Catalog \(Update: \d+, Insert: (\d+)\)'
    unit: count                    # → 36
  - name: index_update             # ( ) がないので一致した部分全体（最初の数字）
    key: log.-1
    regex: '\d+'
    unit: count                    # → 136
  - name: success                  # true → 1
    key: success
    unit: bool                     # → 1
  - name: log_lines                # 配列 → 要素の数
    key: log
    unit: count                    # → 7
  - name: deleted_files            # 一致する行がない → 送信されない
    key: log
    regex: 'Num of deleted files \((\d+)\)'
    unit: count
```

### 8.1 グループ（group）

メトリクスが多いときは `group` を付けると、OpsBoard のチェック結果カードで、同じグループのメトリクスが見出しの下にまとまって表示されます。グループ名は自由な文字列で、そのまま見出しになります。

- `group` は表示のためだけのものです。値の取り出しや条件（`metric: <名前>`）には影響しません。
- メトリクス名は、グループが違っても**チェック内で重複させないでください**。OpsBoard のアラートはチェック名とメトリクス名で値を特定します。
- `group` のないメトリクスは `group` キーなしで送られ、OpsBoard ではグループの前に見出しなしで表示されます。
- グループの並びは、各グループのメトリクスが最初に出てくる順です。

`demo-metric-groups` の例と結果:

```yaml
metrics:
  - {name: success,           key: success, unit: bool}     # group なし
  - {name: scanned_files,     key: log, regex: 'Num of scanned files \((\d+)\)',      unit: count, group: ファイル数}
  - {name: changed_files,     key: log, regex: 'Num of changed files \((\d+)\)',      unit: count, group: ファイル数}
  - {name: transferred_files, key: log, regex: 'Num of transferred files \((\d+)\)',  unit: count, group: ファイル数}
  - {name: catalog_insert,    key: log, regex: 'Catalog \(Update: \d+, Insert: (\d+)\)', unit: count, group: ストア}
  - {name: index_update,      key: log, regex: 'Index \(Update: (\d+)',               unit: count, group: ストア}
```

```json
"metrics": [
  { "name": "success",           "value": 1,     "unit": "bool" },
  { "name": "scanned_files",     "value": 48210, "unit": "count", "group": "ファイル数" },
  { "name": "changed_files",     "value": 1537,  "unit": "count", "group": "ファイル数" },
  { "name": "transferred_files", "value": 1530,  "unit": "count", "group": "ファイル数" },
  { "name": "catalog_insert",    "value": 36,    "unit": "count", "group": "ストア" },
  { "name": "index_update",      "value": 136,   "unit": "count", "group": "ストア" }
]
```

OpsBoard での表示:

```
success 1 bool
ファイル数
  scanned_files 48210 count   changed_files 1537 count   transferred_files 1530 count
ストア
  catalog_insert 36 count   index_update 136 count
```

`external` チェックでも、コマンドが出力する `metrics[]` の要素に `"group": "..."` を書けば同じように送られます。

---

## 9. テンプレート（message / labels）

`message`、`*-rules[].message`、`labels` には Go のテンプレート（[text/template](https://pkg.go.dev/text/template)）を書けます。`{{ }}` の部分が JSON の値に置き換わります。

### 9.1 基本

```yaml
message: '{{.title}} completed ({{.start}} - {{.finish}})'
# → Nightly Backup completed (2026-11-28 02:00:05 - 2026-11-28 02:14:51)
```

- `.` が JSON 全体を指し、`.title` は `title` の値です。
- `{{ }}` の外はそのまま出力されます。

> **テンプレートは必ずクォートで囲むか、ブロック（`|-`）で書いてください。**
> `message: {{.title}}` のように囲まないと、YAML が `{` を別の意味に解釈して
> `yaml: invalid map key: ...` というエラーになり、checks.yaml 全体が読み込めなくなります。
> 正規表現と同じ理由で、**シングルクォート `'...'`** を推奨します。

### 9.2 値の参照

| 書き方 | 結果 | 説明 |
|---|---|---|
| `{{.title}}` | `Nightly Backup` | キーの値 |
| `{{.start}} - {{.finish}}` | `2026-11-28 02:00:05 - 2026-11-28 02:14:51` | |
| `{{.success}}` | `true` | |
| `{{index .log 2}}` | `Transfer: Num of transferred files (1530)` | 配列の 2 番目（0 始まり） |
| `{{index . "title"}}` | `Nightly Backup` | キー名に `-` などを含むときはこの書き方 |
| `{{.nope}}` | `<no value>` | 存在しないキー |

入れ子は `{{.result.summary.count}}` のように続けます。

### 9.3 関数一覧

関数は `{{関数名 引数1 引数2}}` の形で呼びます。引数に関数の結果を使うときは `( )` で囲みます（例: `{{len (grep "x" .log)}}`）。

| 関数 | 書き方 | サンプルでの結果 | 説明 |
|---|---|---|---|
| `len` | `{{len .log}}` | `7` | 配列の要素数（文字列なら長さ） |
| `grep` | `{{grep "^Store" .log \| join " / "}}` | `Store: Catalog (Update: 1, Insert: 36) / Store: Index (Update: 136, Insert: 0)` | 正規表現に一致する要素だけの配列 |
| `len` + `grep` | `{{len (grep "Skipped" .log)}}` | `2` | 一致する行の数 |
| `join` | `{{join ", " .log}}` | `Scan: ..., Cleanup: ..., ...` | 配列を区切り文字でつないだ文字列 |
| `first` | `{{first .log}}` | `Scan: Num of scanned files (48210), Num of changed files (1537)` | 最初の要素（空なら空文字） |
| `last` | `{{last .log}}` | `Store: Index (Update: 136, Insert: 0)` | 最後の要素（空なら空文字） |
| `capture` | ``{{capture `scanned files \((\d+)\)` .log}}`` | `48210` | 最初に一致した部分の `( )` の中（`( )` がなければ一致部分全体）。なければ空文字 |
| `replace` | `{{last .log \| replace "^Store: " ""}}` | `Index (Update: 136, Insert: 0)` | 正規表現に一致した部分を置き換え |
| | ``{{.start \| replace ` .*` ""}}`` | `2026-11-28` | 日付だけ残す |
| `printf` | `{{printf "%s: %d lines" .title (len .log)}}` | `Nightly Backup: 7 lines` | 書式付き出力（`%s` 文字列、`%d` 整数、`%.60s` 先頭60文字） |

`grep` / `join` / `first` / `last` / `capture` / `replace` は ops-worker が追加した関数、それ以外は Go テンプレートの標準関数です。

条件分岐（[9.5](#95-制御構文)）で使う比較・論理の関数:

| 関数 | 意味 | 例 |
|---|---|---|
| `eq` `ne` | 等しい / 等しくない | `{{if eq .title "Nightly Backup"}}...{{end}}` |
| `lt` `le` `gt` `ge` | < / <= / > / >= | `{{if gt (len (grep "Skipped" .log)) 1}}複数あり{{end}}` → `複数あり` |
| `and` `or` `not` | かつ / または / 否定 | `{{if and .success (not (grep "Skipped" .log))}}完全成功{{else}}要確認{{end}}` → `要確認` |

`not (grep ...)` は「一致する要素が1つもない」という意味になります（空の配列は偽として扱われます）。

### 9.4 パイプ `|`

`A | 関数 引数` と書くと、A が関数の**最後の引数**として渡されます。

```
{{grep "^Store" .log | join " / "}}    は    {{join " / " (grep "^Store" .log)}}    と同じ
{{last .log | replace "^Store: " ""}}  は    {{replace "^Store: " "" (last .log)}}   と同じ
```

左から右へ順に加工していく書き方です。

### 9.5 制御構文

| 構文 | 例 | 結果 |
|---|---|---|
| `if` / `else` | `{{if .success}}success{{else}}failure{{end}}` | `success` |
| `with` / `else`（値があるときだけ） | `{{with .nope}}{{.}}{{else}}N/A{{end}}` | `N/A` |
| `range`（繰り返し） | ``{{range grep "Skipped" .log}}[{{capture `\(([^)]+)\)` .}}]{{end}}`` | `[permission denied][file locked]` |
| `range` + 番号 | `{{range $i, $l := grep "^Store" .log}}{{if $i}}, {{end}}{{$l}}{{end}}` | `Store: Catalog (...), Store: Index (...)` |

- `with` と `range` の中では `.` が「その値」「その要素」に変わります。JSON 全体を参照したいときは `$.title` のように `$` を使います。
- `range $i, $l := ...` は、`$i` に番号（0 始まり）、`$l` に要素が入ります。`{{if $i}}, {{end}}` は「2つ目以降の前に `, ` を付ける」という定番の書き方です。

### 9.6 複数行のメッセージと空白の制御

複数行のメッセージは YAML のブロック（`|-`）で書きます。`|-` の下の行は、書いたとおりに改行されます。

`{{-` は直前の空白・改行を、`-}}` は直後の空白・改行を取り除きます。`range` で1行ずつ出すときに使います。

```yaml
message: |-
  {{.title}} ({{.start}} - {{.finish}})
  {{- range .log}}
  - {{.}}
  {{- end}}
```

結果:

```
Nightly Backup (2026-11-28 02:00:05 - 2026-11-28 02:14:51)
- Scan: Num of scanned files (48210), Num of changed files (1537)
- Cleanup: Num of expired snapshots (3), Num of removed files (0)
- Transfer: Num of transferred files (1530)
- Transfer: Skipped (permission denied): /srv/share/hr/payroll.xlsx
- Transfer: Skipped (file locked): /srv/db/app.sqlite, ...
- Store: Catalog (Update: 1, Insert: 36)
- Store: Index (Update: 136, Insert: 0)
```

`{{-` を使わないと、`range` の行や `end` の行の改行もそのまま出力されて、空行が入ります。

### 9.7 バックスラッシュと改行の書き方

テンプレートの中の文字列は、`"..."` と `` `...` `` の2通りで書けます。

| 書き方 | `\` の扱い | 用途 |
|---|---|---|
| `` `...` ``（バッククォート） | そのまま | **正規表現はこちらがおすすめ**: ``{{capture `\((\d+)\)` .log}}`` |
| `"..."` | `\` を2つ重ねる必要がある | `{{capture "\\((\\d+)\\)" .log}}`（上と同じ意味） |

改行の入れ方:

| 場所 | 書き方 |
|---|---|
| `{{ }}` の中の `"..."` | `"\n"` で改行になる（例: `{{join "\n" .log}}`） |
| `{{ }}` の外 | `\n` と書いても改行にならない。ブロック（`\|-`）で実際に改行する |

### 9.8 注意点

| 書き方 | 結果 | 対処 |
|---|---|---|
| `{{.nope}}`（存在しないキー） | `<no value>` | `{{with .nope}}{{.}}{{else}}N/A{{end}}` |
| `{{len .nope}}`（存在しないキーの `len`） | **チェック全体が `error`** になる（`rendering message: ... error calling len ...`） | `{{len (grep "." .nope)}}` は `0` になる。または `with` で囲む |
| `{{.log}}` / `{{grep "^Store" .log}}`（配列をそのまま出力） | `[Store: Catalog ... Store: Index ...]` のように `[ ]` 付き・空白区切りになる | `join` でつなぐ |

### 9.9 デモ

`demo-templates` は 9.2〜9.5 の主な書き方をまとめたものです。

```yaml
message: |-
  title:      {{.title}}
  index:      {{index .log 2}}
  len:        {{len .log}}
  count:      {{len (grep "Skipped" .log)}}
  first:      {{first .log}}
  last:       {{last .log}}
  grep+join:  {{grep "^Store" .log | join " / "}}
  capture:    {{capture `scanned files \((\d+)\)` .log}}
  replace:    {{last .log | replace "^Store: " ""}}
  printf:     {{printf "%s: %d lines" .title (len .log)}}
  if:         {{if .success}}success{{else}}failure{{end}}
  with:       {{with .nope}}{{.}}{{else}}N/A{{end}}
  range:      {{range grep "Skipped" .log}}[{{capture `\(([^)]+)\)` .}}]{{end}}
```

```
title:      Nightly Backup
index:      Transfer: Num of transferred files (1530)
len:        7
count:      2
first:      Scan: Num of scanned files (48210), Num of changed files (1537)
last:       Store: Index (Update: 136, Insert: 0)
grep+join:  Store: Catalog (Update: 1, Insert: 36) / Store: Index (Update: 136, Insert: 0)
capture:    48210
replace:    Index (Update: 136, Insert: 0)
printf:     Nightly Backup: 7 lines
if:         success
with:       N/A
range:      [permission denied][file locked]
```

### 9.10 Markdown で出力する（message_format）

`message_format: markdown` を指定すると、メッセージ（`message` と `*-rules[].message`）でオブジェクトや配列をそのまま出力したとき（`{{.os_update}}`）に、Markdown に変換します。見出しと単位は JSON の `_metadata` から取ります。

[sample-report.json](../examples/jsonfile/sample-report.json)（一部）:

```json
{
  "_metadata": {
    "os_update":       { "title": "OSアップデート状況" },
    "os_update.total": { "title": "対象端末数", "unit": "台" },
    "os_update.ng":    { "title": "未更新端末数", "unit": "台", "description": "OSが最新でない端末の数" },
    ...
  },
  "os_update": {
    "total": 1100,
    "ng": 34,
    "ng_hosts": [
      { "status": "Error", "count": 30, "ip_addresses": ["192.0.2.1", "192.0.2.2", "192.0.2.3"] },
      { "status": "Pending", "count": 4, "ip_addresses": ["192.0.2.41", "192.0.2.42"] }
    ]
  },
  "vuln_host": { ... }
}
```

```yaml
message_format: markdown
message: '{{.os_update}}'
```

結果:

```markdown
# OSアップデート状況
## 対象端末数
1100 台
## 未更新端末数
34 台
## ng_hosts
- status: Error
  count: 30
  ip_addresses: [192.0.2.1, 192.0.2.2, 192.0.2.3]
- status: Pending
  count: 4
  ip_addresses: [192.0.2.41, 192.0.2.42]
```

変換のしかた:

| 値 | 出力 |
|---|---|
| オブジェクト | タイトルを `#` 見出しにし、その下に各キーを1段下の見出し（`##`、`###`、…）で並べる。キーは JSON に書かれた順 |
| 数値・文字列・true/false | 値。単位があれば `1100 台` のように後ろに付ける |
| null | `null` |
| 配列 | 箇条書き（`- `）。1要素が1項目 |
| 配列の要素のオブジェクト | 1キー1行の `キー: 値`。2つ目以降のキーは `- ` の位置に合わせて字下げする。値の中の配列は `[a, b]`、オブジェクトは `{キー: 値}` |
| 7段目より深い値 | 見出しにせず `タイトル: 値` の1行（Markdown の見出しは6段まで） |

`_metadata` の書き方:

- キーは、`_metadata` を持つオブジェクトから見た `.` 区切りのパスです（`os_update.total`）。`title` を見出しに、`unit` を単位に使います。`description` などそれ以外の項目は出力しません。
- `_metadata` にないキーは、キー名がそのまま見出しになります（上の `ng_hosts`）。
- `_metadata` 自体は出力しません。
- `_metadata` はどの階層に置いても、その下の値に使われます。たとえば `{"detail": {"_metadata": {...}, "os_update": {...}}}` なら、`{{.detail.os_update}}` で上と同じ結果になります。

書き方による違い:

| 書き方 | 結果 |
|---|---|
| `{{.os_update}}` | 上の結果 |
| `{{.os_update.ng_hosts}}` | `# ng_hosts` の下に箇条書き |
| `{{index .os_update.ng_hosts 0}}` | `status: Error, count: 30, ip_addresses: [192.0.2.1, 192.0.2.2, 192.0.2.3]`（見出しなし・1行） |
| `{{.}}` | JSON 全体。最上位のキーがそれぞれ `#` 見出しになる |
| `{{.os_update.total}}` | `1100`（オブジェクト・配列以外はこれまでどおり。単位も付かない） |

- テキストやほかの値と混ぜて書けます。`range` の中で `{{.}}` と書くと、要素ごとに `status: Error, ...` の1行になります。
- `labels` は対象外です（これまでどおり）。
- `message_format` を指定しない（または `text`）ときは、オブジェクトはこれまでどおり `map[...]` の形で出力されます。
- 配列の要素は、表示が右端で折り返されても `- ` で区切りがわかります。改行を `<br>` として扱わない Markdown 表示では、1つの要素の中のキーは1行につながって表示されます。

`demo-markdown` は2つのオブジェクトを続けて出力する例です。`vuln_host` の2つ目の要素は `elapsed_days` が `null` です。

```bash
./ops-worker --checks examples/jsonfile/checks.yaml demo-markdown
```

```yaml
message_format: markdown
message: |-
  {{.os_update}}
  {{.vuln_host}}
```

```markdown
# OSアップデート状況
（上と同じ）
# 脆弱性のある端末
## 対象端末数
1100 台
## 脆弱性のある端末数
3 台
## ng_hosts
- status: Vulnerable
  elapsed_days: 120
  count: 2
  ip_addresses: [198.51.100.10, 198.51.100.11]
- status: Vulnerable
  elapsed_days: null
  count: 1
  ip_addresses: [198.51.100.20]
```

---

## 10. ファイルのエラーと鮮度（max_age）

ファイル自体に問題があるときは、ルールを評価せずに `error` を送ります。

| 状況 | message |
|---|---|
| ファイルがない | `failed to stat file: stat /var/lib/backup/nope.json: no such file or directory` |
| JSON として壊れている | `failed to parse file as JSON: unexpected end of JSON input` |
| `max_age: 90000` で 2 日前のファイル | `file is stale: last modified 48h0m0s ago (max_age 25h0m0s)` |

`max_age` を指定しないと、バッチが止まってファイルが更新されなくなっても、古い結果を送り続けます。定期実行の結果ファイルには `max_age` を指定することをおすすめします（例: 毎日実行なら `90000` = 25時間）。

---

## 11. 設定ミスの検出

設定の誤りは、`--checks` での確認時やサービス起動時に検出されます。

| 誤り | エラー |
|---|---|
| 演算子のつづり間違い（`matchs`） | `invalid options: unknown key "matchs" in condition` |
| ルールのリスト名の誤り（`ok_rules`） | `invalid options: unknown key "ok_rules" in options` |
| ルールに `status` を書いた | `invalid options: unknown key "status" in rule` |
| 正規表現の誤り（`'Skipped ('`） | ``error-rules[0].when: matches: invalid regex: error parsing regexp: missing closing ): `Skipped (` `` |
| `when` がない | `warn-rules[0]: when is required` |
| 演算子がない（`{key: log}`） | `ok-rules[0].when: no operator given for "log" (use exists, equals, ...)` |
| `message_format` の値の誤り（`html`） | `message_format: unknown format "html" (use text or markdown)` |
| テンプレートの閉じ忘れ（`'{{.title'`） | `ok-rules[0].message: invalid template: template: ok-rules[0].message:1: unclosed action` |
| テンプレートをクォートしていない | `parsing checks file: yaml: invalid map key: ...` |
| 正規表現をダブルクォートで囲んだ | `parsing checks file: yaml: line N: found unknown escape character` |

サービスモードでは、影響範囲が2通りあります。

- **options の誤り**（上の表の大部分）: そのチェックだけがスキップされ、ログに `WARN: skipping check "..."` が出ます。他のチェックは動きます。
- **YAML として読めない**（`parsing checks file: ...`）: checks.yaml 全体が読めないため、サービスが起動しません。

---

## 12. レシピ集

### スキップの件数と一覧を出す

```yaml
message: |-
  {{.title}}: skipped x{{len (grep "Skipped" .log)}}
  {{- range grep "Skipped" .log}}
  - {{replace "^Transfer: Skipped " "" .}}
  {{- end}}
```

```
Nightly Backup: skipped x2
- (permission denied): /srv/share/hr/payroll.xlsx
- (file locked): /srv/db/app.sqlite, ...
```

### 括弧の中（スキップの理由）だけを並べる

```yaml
message: 'Skipped: {{range $i, $l := grep "Skipped" .log}}{{if $i}}, {{end}}{{capture `\(([^)]+)\)` $l}}{{end}}'
```

```
Skipped: permission denied, file locked
```

### 特定の理由だけを対象にする

```yaml
warn-rules:
  - when:
      key: log
      matches: 'Skipped \((file locked|disk full)\)'
    message: '{{grep `Skipped \((file locked|disk full)\)` .log | join " / "}}'
```

`permission denied` の行は対象外になり、`file locked` の行だけがメッセージに入ります。

### 長い行を切り詰める

```yaml
message: '{{printf "%.60s" (index (grep "file locked" .log) 0)}}...'
```

```
Transfer: Skipped (file locked): /srv/db/app.sqlite, /srv/db...
```

### しきい値で warn と error を分ける

範囲が重ならないように `gte` と `lt` を組み合わせます。

```yaml
metrics:
  - {name: changed_files, key: log, regex: 'Num of changed files \((\d+)\)', unit: count}
error-rules:
  - when: {metric: changed_files, gte: 10000}
    message: 'Too many changed files: {{capture `Num of changed files \((\d+)\)` .log}}'
warn-rules:
  - when: {metric: changed_files, gte: 1000, lt: 10000}
    message: 'Many changed files: {{capture `Num of changed files \((\d+)\)` .log}}'
```

サンプル（1537件）では `warn`、`Many changed files: 1537` になります。warn 側を `gte: 1000` だけにすると、10000 以上のときに error と warn の両方のメッセージが出ます。

### success でもログにエラーがあれば error

ok-rules で「success が true」と「ログに Error がない」の両方を条件にします。

```yaml
ok-rules:
  - when: {key: success, equals: true}
  - when: {not: {key: log, matches: '^Store: .*Error'}}
    message: '{{grep "Error" .log | join " / "}}'
```

sample-failed.json では次のようになります。

```
ok-rules[0] not met: success == true (actual: false)
Store: Error: destination disk is full
```

### 値がないときの既定値

```yaml
message: 'host={{with .host}}{{.}}{{else}}unknown{{end}}'
```

```
host=unknown
```

### ラベルを整形する

```yaml
labels:
  title: '{{.title}}'
  date: '{{.start | replace ` .*` ""}}'
  result: '{{if .success}}success{{else}}failure{{end}}'
```

```json
{"date": "2026-11-28", "path": "...", "result": "success", "title": "Nightly Backup"}
```

### 同じ設定を別のファイルに使い回す

YAML のアンカー（`&名前`）とマージ（`<<: *名前`）を使うと、options を引き継いで一部だけ上書きできます。

```yaml
checks:
  - name: backup-web
    type: jsonfile
    schedule: "*/10 * * * *"
    options: &backup
      path: /var/lib/backup/web/result.json
      ok-rules: [...]
  - name: backup-db
    type: jsonfile
    schedule: "*/10 * * * *"
    options:
      <<: *backup
      path: /var/lib/backup/db/result.json
```
