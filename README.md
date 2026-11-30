# ops-worker

ops-worker は、Ubuntu 向けの軽量なマシン状態監視エージェントです。systemd サービスとして動作し、システムの状態を収集して JSON でリモートサーバに送信します。

## 機能

- CPU・メモリ・ディスク使用率の監視
- プロセスと Docker コンテナの稼働チェック
- 外部コマンドとの連携
- JSON ファイルの評価（ルールによる status（`ok` / `warn` / `error`）の判定と、テンプレートによるメッセージの整形）
- チェックごとの cron 形式のスケジュール
- 定期的なヘルスチェックの送信
- 起動時の初回チェック実行
- TLS 対応

## インストール

```bash
curl -fsSL https://raw.githubusercontent.com/shok1122/ops-worker/main/install.sh | sudo bash -s <tag>
```

例:

```bash
curl -fsSL https://raw.githubusercontent.com/shok1122/ops-worker/main/install.sh | sudo bash -s v1.0.0
```

スクリプトは次の処理を行います。
1. バイナリをダウンロードし、`/usr/local/bin/ops-worker` に配置する
2. `/etc/ops-worker/` を作成し、サンプルの設定ファイルを置く（すでにある場合は何もしない）
3. systemd サービスを登録して起動する

環境に合わせて `/etc/ops-worker/config.yaml` と `/etc/ops-worker/checks.yaml` を編集してください。

## 使い方

ops-worker には3つのモードがあります。

```
ops-worker <check-type> [args]                  チェックを実行し、結果を標準出力に表示
ops-worker --send <check-type> [args]           チェックを1回実行し、結果をサーバに送信
ops-worker --service [flags]                    サービスとして常駐
```

### 単発モード（設定ファイル不要）

チェックを実行し、結果を JSON で標準出力に表示します。

```bash
ops-worker cpu
ops-worker memory
ops-worker disk /var/log
ops-worker process nginx
ops-worker docker my-app
ops-worker external /usr/local/bin/my-check.sh
ops-worker jsonfile /var/lib/backup/result.json
```

`--checks` とチェック名を指定すると、checks ファイルに書いた定義どおりにチェックを実行できます（`jsonfile` のルールを試すときに便利です）。

```bash
ops-worker --checks /etc/ops-worker/checks.yaml nightly-backup
```

### 送信モード

チェックを1回実行し、結果をサーバに送信します（設定ファイルが必要です）。

```bash
ops-worker --send cpu
ops-worker --send --config /etc/ops-worker/config.yaml disk /var/log
ops-worker --send --checks /etc/ops-worker/checks.yaml nightly-backup
```

### サービスモード

常駐して、checks.yaml に cron 形式（5フィールド）で書いたスケジュールに従ってチェックを実行します。スケジュールは ops-worker 自身が管理するので、OS の cron は使いません（設定ファイルが必要です）。通常は systemd サービスとして起動します（[systemd](#systemd) を参照）。

```bash
ops-worker --service
ops-worker --service --config /etc/ops-worker/config.yaml
ops-worker --service --config /etc/ops-worker/config.yaml --checks /etc/ops-worker/checks.yaml
```

起動時にすべてのチェックを1回ずつ実行し、その後は cron スケジュールに従って実行します。

## 設定

### config.yaml

```yaml
server:
  host: "example.com"
  port: 8443
  tls: true
  worker_id: "my-worker"
  worker_secret: "secret-password"
  timeout: 10          # HTTP のタイムアウト秒数（既定: 10）
healthcheck:
  schedule: "*/5 * * * *"
checks_file: "/etc/ops-worker/checks.yaml"  # 既定値
```

### checks.yaml

各チェックには、名前・種別・cron スケジュールと、種別ごとのオプションを指定します。

```yaml
checks:
  - name: cpu
    type: cpu
    schedule: "*/1 * * * *"
    options: {}

  - name: memory
    type: memory
    schedule: "*/1 * * * *"
    options: {}

  - name: disk-root
    type: disk
    schedule: "*/5 * * * *"
    options:
      path: "/"

  - name: nginx-process
    type: process
    schedule: "*/1 * * * *"
    options:
      process_name: "nginx"

  - name: my-container
    type: docker
    schedule: "*/1 * * * *"
    options:
      container_name: "my-app"

  - name: custom
    type: external
    schedule: "*/5 * * * *"
    options:
      command: "/usr/local/bin/check.sh"
      args: []
      timeout: 10

  - name: nightly-backup
    type: jsonfile
    schedule: "*/10 * * * *"
    options:
      path: "/var/lib/backup/result.json"
      ok-rules:
        - when:
            key: success
            equals: true
      warn-rules:
        - when:
            key: log
            matches: 'Skipped'
```

### チェックの種別

| 種別 | 内容 | オプション |
|------|------|-----------|
| `cpu` | CPU 使用率 | - |
| `memory` | メモリ使用率 | - |
| `disk` | ディスク使用率 | `path`（既定: `/`） |
| `process` | プロセスの稼働チェック | `process_name` |
| `docker` | Docker コンテナのチェック | `container_name` |
| `external` | 外部コマンド | `command`, `args`, `timeout` |
| `jsonfile` | JSON ファイルをルールで評価 | `path`, `max_age`, `ok-rules`, `warn-rules`, `error-rules`, `message`, `labels`, `metrics`, `details`（下記参照） |

### external チェックの出力形式

外部コマンドは、標準出力に次の形式の JSON を出力する必要があります。

```json
{
  "status": "ok",
  "message": "all good",
  "metrics": [{"name": "value", "value": 42.0, "unit": "count", "group": "queue"}],
  "labels": {"key": "value"},
  "details": [{"title": "jobs", "group": "queue", "rows": [{"item": "oldest", "info": "job-123 (2h)"}]}]
}
```

### jsonfile チェック

JSON ファイル（バッチ処理の結果ファイルなど）を読み込み、ルールに従って status を決め、サーバに送る message・labels・metrics を整形します。

**全機能の設定例（条件、メトリクス、`len` / `grep` / `range` などのテンプレート関数、レシピ集）とその実行結果は [docs/jsonfile.md](docs/jsonfile.md) にまとめています。** 実行できる例は [examples/jsonfile/](examples/jsonfile/) にあります。

例: 次のバックアップジョブは成功していますが、一部のファイルがスキップされている（ログに `Skipped` がある）ため、`warn` として報告します。

```json
{
  "title": "Nightly Backup",
  "start": "2026-11-28 02:00:05",
  "finish": "2026-11-28 02:14:51",
  "success": true,
  "log": [
    "Scan: Num of scanned files (48210), Num of changed files (1537)",
    "Transfer: Num of transferred files (1530)",
    "Transfer: Skipped (permission denied): /srv/share/hr/payroll.xlsx",
    "Store: Catalog (Update: 1, Insert: 36)"
  ]
}
```

```yaml
  - name: nightly-backup
    type: jsonfile
    schedule: "*/10 * * * *"
    options:
      path: "/var/lib/backup/result.json"
      max_age: 90000
      message: '{{.title}} completed ({{.start}} - {{.finish}})'
      labels:
        title: '{{.title}}'
        finished_at: '{{.finish}}'
      metrics:
        - name: changed_files
          key: log
          regex: 'Num of changed files \((\d+)\)'
          unit: count
      ok-rules:                        # すべて満たせば ok。満たさなければ error
        - when:                        # success が true であること
            key: success
            equals: true
          message: '{{.title}} failed: {{last .log}}'
      warn-rules:                      # どれか1つでも当てはまれば warn
        - when:                        # スキップされたファイルがある
            key: log
            matches: 'Skipped'
          message: '{{.title}}: {{grep "Skipped" .log | join " / "}}'
```

サーバに送信される結果:

```json
{
  "name": "nightly-backup",
  "type": "jsonfile",
  "status": "warn",
  "message": "Nightly Backup: Transfer: Skipped (permission denied): /srv/share/hr/payroll.xlsx",
  "metrics": [{"name": "changed_files", "value": 1537, "unit": "count"}],
  "labels": {"title": "Nightly Backup", "finished_at": "2026-11-28 02:14:51", "path": "/var/lib/backup/result.json"}
}
```

#### オプション

| キー | 説明 |
|-----|------|
| `path` | 読み込む JSON ファイル（必須） |
| `max_age` | 秒数。ファイルの更新時刻がこれより古ければ `error`（古いファイル）とする。省略するとチェックしない |
| `ok-rules` | 正常であるための条件のリスト。すべて満たせば `ok`、満たさないものがあれば `error`（[ルールと status](#ルールと-status) を参照） |
| `warn-rules` | どれか1つでも当てはまれば `warn` になるルールのリスト |
| `error-rules` | どれか1つでも当てはまれば `error` になるルールのリスト |
| `*-rules[].when` | 条件（必須。下記参照） |
| `*-rules[].message` | メッセージのテンプレート。ok-rules は満たさなかったとき、warn-rules / error-rules は当てはまったときに結果へ追加する |
| `message` | 既定のメッセージのテンプレート。どのルールからもメッセージが得られなかったとき（正常時など）に使う |
| `message_separator` | 複数のメッセージをつなぐ区切り文字（既定: 改行 `"\n"`） |
| `labels` | ラベル名 → テンプレートの対応。`path` は常に付く |
| `details[]` | `key`、`group`（任意）。オブジェクトや配列を「項目 \| 情報」の表にして送る（下記参照） |
| `metrics[]` | `name`、`key`、`regex`（任意）、`unit`（任意）、`group`（任意）。`expand: true` でオブジェクトの中の数値をまとめてメトリクスにする（`name_prefix` は任意）（下記参照） |

不明なキーは起動時にエラーになるため、`matchs` のようなつづり間違いは、黙って一致しないままになるのではなくエラーとして報告されます。ファイルがない・読めない、または JSON として不正な場合は `error` になります。

#### ルールと status

| リスト | status | message が出るとき |
|---|---|---|
| `ok-rules` | 1つでも満たさなければ `error` | 満たさなかったとき。`message` がなければ、条件と実際の値を `ok-rules[1] not met: success == true (actual: false)` のように自動で表示 |
| `warn-rules` | 1つでも当てはまれば `warn` | 当てはまったとき |
| `error-rules` | 1つでも当てはまれば `error` | 当てはまったとき |

- ルールはすべて評価します。全体の status は重い方（`ok` < `warn` < `error`）です。どのリストも省略できます
- message は、ok-rules で満たさなかったもの → error-rules で当てはまったもの → warn-rules で当てはまったもの の順に、すべてを `message_separator` でつなぎます。warn-rules / error-rules で `message` のないルールは何も追加しません

上の例で、`success` が `false` で、ログに `Skipped` の行が複数ある場合、status は `error`、message は次のようになります。

```
Nightly Backup failed: Store: Error: destination disk is full
Nightly Backup: Transfer: Skipped (permission denied): /srv/share/hr/payroll.xlsx / Transfer: Skipped (file locked): /srv/db/app.sqlite, ...
```

`matches` はどれか1つの要素が一致すれば成立し、`grep` は一致したすべての要素を返すので、`Skipped` の行が何行あってもすべて報告されます。1行ずつ改行して並べたい場合は、YAML のブロックスカラーを使います（シングルクォートで囲んだ YAML 文字列に `\n` と書いても改行になりませんが、`{{ }}` の中の `"\n"` は改行になります）。

```yaml
      warn-rules:
        - when:
            key: log
            matches: 'Skipped'
          message: |-
            {{len (grep "Skipped" .log)}} skipped:
            {{grep "Skipped" .log | join "\n"}}
```

#### キー

`key` には JSON の中の場所を `.` 区切りで指定します。例: `title`、`result.summary.count`、`log.0`（先頭の要素）、`log.-1`（最後の要素）。

#### 条件

条件には、`key`（JSON の値）か `metric`（`metrics` で取り出した値）のどちらかと、1つ以上の演算子を指定します。1つの条件に複数の演算子を書いた場合は、すべてを満たす必要があります。存在しないキーは `null` として扱います。

| 演算子 | 一致する条件 |
|--------|-------------|
| `exists: true/false` | キーがある / ない |
| `equals: <値>` | 値が等しい（数値、文字列、真偽値、`null`、配列、オブジェクト） |
| `not_equals: <値>` | 値が等しくない（キーがない場合も成立） |
| `contains: <値>` | 配列: その値と等しい要素がある / 文字列: 部分一致 / オブジェクト: そのキーがある |
| `matches: <正規表現>` | 文字列: 一致する / 配列: どれか1つの要素が一致する |
| `gt`, `gte`, `lt`, `lte` | 数値の比較（数字だけの文字列も可） |

`all: [...]`、`any: [...]`、`not: {...}` で条件を組み合わせられます。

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

#### メトリクス

各エントリは、`key` の値から1つのメトリクスを作ります。

- `regex` あり: 最初に一致した要素（または値そのもの）から、キャプチャグループ1（なければ一致した部分全体）を数値として取り出す
- `regex` なし: 数値はそのまま、`true` / `false` は 1 / 0、数字だけの文字列は数値に変換、配列・オブジェクトは要素数

値を取り出せなかったメトリクスは送信されません。取り出したメトリクスは、条件の中で `metric: <名前>` として使えます。

`group` を付けると、OpsBoard で同じグループのメトリクスが見出しの下にまとめて表示されます（表示のためだけのもので、メトリクス名はグループによらずチェック内で一意にしてください。[docs/jsonfile.md](docs/jsonfile.md#81-グループgroup) を参照）。

`expand: true` を付けると、`key` のオブジェクトの直下にある数値を1つずつメトリクスにします（`{key: os_update, expand: true}`）。名前と単位は JSON の `_metadata` の title / unit、グループはそのオブジェクトの title（なければキー名）になります。チェック内でメトリクス名が重複すると `error` になるので、`_metadata` の title を変えるか `name_prefix` で区別してください（[docs/jsonfile.md](docs/jsonfile.md#82-オブジェクトをまとめてメトリクスにするexpand) を参照）。

`details` には、メトリクスにならない情報（IP アドレスの一覧など）を「項目 | 情報」の2列の表にして送る値を書きます（`{key: os_update.ng_hosts}`）。オブジェクトの配列は要素ごとに1つの表になり、項目と単位は `_metadata` の title / unit から取ります。表は、値を含むオブジェクトの title のグループ（`expand` で作ったメトリクスと同じ見出し）の下に表示されます。表示のためだけのもので、アラートには使われません（[docs/jsonfile.md](docs/jsonfile.md#83-数値でない情報を表で見せるdetails) を参照）。

#### テンプレート

`message` と `labels` には Go の [text/template](https://pkg.go.dev/text/template) を使います。ルートは JSON データです。例: `{{.title}}`、`{{.result.count}}`、`{{index . "key-with-dash"}}`、`{{len .log}}`。存在しないキーは `<no value>` と表示されます。Go の標準関数（`len`、`index`、`printf`、`eq`、`if`、`range` など）が使えます。すべての関数と例は [docs/jsonfile.md](docs/jsonfile.md#9-テンプレートmessage--labels) を参照してください。ops-worker が追加した関数は次のとおりです。

| 関数 | 例 | 結果 |
|------|----|------|
| `grep` | `{{grep "Skipped" .log}}` | 正規表現に一致する要素 |
| `join` | `{{grep "Skipped" .log \| join " / "}}` | 要素を区切り文字でつないだ文字列 |
| `first`, `last` | `{{last .log}}` | 最初 / 最後の要素（空なら `""`） |
| `capture` | `{{capture "changed files \\((\\d+)\\)" .log}}` | 最初に一致した部分のキャプチャグループ1 |
| `replace` | `{{last .log \| replace "^Store: " ""}}` | 正規表現による置換 |

テンプレートの文字列リテラルの中では、バックスラッシュを2つ重ねる（`"\\d+"`）か、バッククォートで囲んだ raw 文字列（`` `\d+` ``）を使う必要があります。

## CLI フラグ

```
--config PATH   設定ファイルのパス（既定: /etc/ops-worker/config.yaml）
--checks PATH   checks ファイルのパス。サービスモードでは config の checks_file より優先。
                単発 / 送信モードでは、引数をこのファイル内のチェック名として扱う。
--send          チェックを1回実行し、結果をサーバに送信
--service       サービスとして常駐
--version       バージョンを表示して終了
```

## ビルド

```bash
go build -o ops-worker .
```

## systemd

```bash
systemctl status ops-worker
systemctl restart ops-worker
journalctl -u ops-worker -f
```
