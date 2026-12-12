# byo-cli-agents

[![Build](https://img.shields.io/github/actions/workflow/status/antfrog/byo-cli-agents/image.yaml?branch=main&label=build)](https://github.com/antfrog/byo-cli-agents/actions/workflows/image.yaml)
[![Lint](https://img.shields.io/github/actions/workflow/status/antfrog/byo-cli-agents/lint.yaml?branch=main&label=lint)](https://github.com/antfrog/byo-cli-agents/actions/workflows/lint.yaml)
[![GHCR](https://ghcr-badge.egpl.dev/antfrog/byo-cli-agents/latest_tag?label=ghcr&color=%23007ec6)](https://github.com/antfrog/byo-cli-agents/pkgs/container/byo-cli-agents)
[![Go Version](https://img.shields.io/github/go-mod/go-version/antfrog/byo-cli-agents)](go.mod)
[![License](https://img.shields.io/github/license/antfrog/byo-cli-agents)](LICENSE)

[English](README.md) | [한국어](README.ko.md) | 日本語

OAuth でサインインしたコーディング CLI を Kubernetes 上で BYO（Bring Your Own）**A2A（Agent-to-Agent）** エージェントとして実行するプロジェクトです。

`byo-cli-agents` は CLI ベースのエージェントを A2A テキストチャットプロトコルで提供します（現在は [kagent](https://kagent.dev/) の BYO エージェントランタイムと連携し、[Antigravity CLI (`agy`)](https://antigravity.google/docs/install/?tab=cli) の ACP に対応しており、今後ほかの OAuth CLI バックエンドへの拡張も予定しています）。

---

## 仕組み

1 つのコンテナイメージが **Actor** と **Runner** の 2 つの役割で動作します。

```mermaid
flowchart LR
    K["kagent (A2A)"] -->|"A2A テキストチャット"| A["Actor (byo-cli-agents actor)"]
    A -->|"HTTP POST /v1/turn + プレースホルダートークン"| E["Agent Substrate Egress"]
    E -->|"AGY_BRIDGE_TOKEN に置換"| R["Runner (byo-cli-agents runner)"]
    R -->|"stdin/stdout ACP 通信"| CLI["Antigravity CLI (/opt/agy/agy)"]
```

1. **Actor (`byo-cli-agents actor`)** — kagent の BYO A2A エージェントとして動作します。A2A 経由でテキストメッセージを受け取り、コンテキストごとの Antigravity セッション ID を管理しながら各ターンを Runner に転送します。
2. **Runner (`byo-cli-agents runner`)** — プライベートネットワーク上で動作します。共有の Bearer トークンを検証し、標準入出力（stdin/stdout）経由で `/opt/agy/agy acp` を呼び出して応答を返します。
3. **インストーラー (`/usr/local/bin/install-agy`)** — Runner と同じ Pod 内の init コンテナで実行します。Pod 起動時に Google の公式リリースマニフェストから最新の Antigravity CLI を取得する（または `AGY_VERSION` で指定したバージョンを取得する）仕組みで、SHA-512 チェックサムとバージョンを検証した上で `/opt/agy/agy` に配置します。

---

## 動作要件

- **kagent**: `1.0.1`
- **Agent Substrate**: `1.0.0`
- **プラットフォーム**: `linux/amd64`
- **コンテナユーザー**: UID/GID `1000:1000` で実行

---

## デプロイ手順

### 1. Runner をデプロイする

コンテナイメージを**プライベートネットワーク**上で `runner` 引数を指定して実行します。

- **Init コンテナ**: 同じイメージをエントリポイント `/usr/local/bin/install-agy` で実行します。init コンテナと Runner コンテナの両方に、書き込み可能な共有ボリュームを `/opt/agy` としてマウントしてください。
  - デフォルト（`AGY_VERSION` 未設定または `latest`）では、Pod 起動時に Google の公式リリースマニフェストを確認し、最新の Antigravity CLI をインストールまたは更新します（`/opt/agy/agy` がすでに対象バージョンと一致する場合は再ダウンロードをスキップします）。
  - 特定バージョンに固定する場合は、`AGY_VERSION`（例: `1.5.25-4542227695927296`）と `AGY_SHA512` を設定してください（カスタム HTTPS ミラーを使う場合は `AGY_URL` も指定できます）。
- **書き込み可能なディレクトリ**: Runner のホームディレクトリ（`/home/agy`）と作業領域（`/tmp`）に書き込み可能なストレージをマウントしてください（UID/GID `1000` から書き込み可能である必要があります）。
- **認証トークン**: Kubernetes Secret から `AGY_BRIDGE_TOKEN` を設定してください（**32 バイト以上**が必要です）。
- **ポートとヘルスチェック**: Runner はポート `8080` で待ち受け、`GET /readyz` を提供します（HTTP サーバー稼働時に `204` を返します）。

### 2. Google アカウントにサインインする

Runner は `/home/agy` に保存された Google アカウントで Antigravity に認証します。Runner の Pod 内でアカウント所有者としてサインインしてください。

```sh
kubectl exec -it deployment/agy -- env HOME=/home/agy /opt/agy/agy acp --login
```

*（`deployment/agy` は実際の Runner の Deployment 名に置き換えてください。）*

> **注意:** `/home/agy` が初期化・再作成された場合は、再度サインインが必要です。

### 3. Actor（kagent BYO エージェント）をデプロイする

kagent の BYO エージェントで、同じイメージを `actor` 引数を指定して実行するよう設定します。

- **Runner URL**: `AGY_RUNNER_URL` に Runner の HTTP オリジンを設定してください（例: `http://agy-runner.default.svc.cluster.local:8080`）。
- **Egress ポリシー**: Agent Substrate の egress ポリシーを設定し、該当オリジン宛のリクエストに含まれるプレースホルダーの `Authorization` Bearer ヘッダーを、Runner 用の `AGY_BRIDGE_TOKEN` Secret に置き換えるようにしてください。
- **指示**: AgentTemplate に `systemPrompt` を設定すると、Actor は各会話の最初のターンにのみその指示を付けます（最初のターンは指示とメッセージの合計で最大 16 KiB）。
- **マウントパス**: Actor は `/config` から kagent のブートストラップ設定を読み込み、コンテキストごとの Antigravity セッション ID を `/data/sessions` に保存します。従来の `/data/agy-session-id` を使用していたバージョンからアップグレードした場合、既存の会話も次のターンから新しい Antigravity セッションで開始されます。

### 設定一覧

| コンポーネント | 引数 / エントリポイント | 環境変数 | ボリューム / パス | ネットワーク |
| --- | --- | --- | --- | --- |
| **Init コンテナ** | `/usr/local/bin/install-agy` | `AGY_VERSION`（任意、デフォルト `latest`）、`AGY_SHA512`（任意、過去バージョンの固定または `AGY_URL` 指定時は必須）、`AGY_URL`（任意） | `/opt/agy`（書き込み可、Runner と共有） | Google へのアウトバウンド HTTPS |
| **Runner** | `runner` | `AGY_BRIDGE_TOKEN`（Secret、32 バイト以上） | `/opt/agy`（init と共有）、`/home/agy`（書き込み可）、`/tmp`（書き込み可） | `:8080` で待機（`GET /readyz`, `POST /v1/turn`） |
| **Actor** | `actor` | `AGY_RUNNER_URL` | `/config`（kagent ブートストラップ）、`/data`（セッション状態） | kagent A2A、Substrate 経由で Runner へ送信 |

---

## セキュリティと制限事項

- **単一アカウント所有者限定**: Runner はサインインした Google アカウントを使用します。アクセスはそのアカウントの所有者のみに制限してください。
- **テキストのみ対応**: テキストメッセージのみ受け付けます（プロンプト最大 16 KiB、応答最大 256 KiB、1 ターンあたりタイムアウト 2 分）。
- **同時処理は 1 ターンのみ**: Runner は 1 度に 1 つのターンしか処理しません。重複するリクエストには HTTP `429` を返します。
- **Plan モード**: Antigravity は `plan` モードで動作し、ACP の権限リクエストは自動的に拒否されます。
- **利用規約**: コンテナイメージに含まれるのはこのランタイム本体とインストーラースクリプトのみです。Antigravity CLI はインストーラーが Google から直接ダウンロードします。Antigravity の利用には [Google の利用規約](https://antigravity.google/terms)が適用されます。

---

## 開発とリリース

### ローカルビルド・テスト

```sh
# ユニットテストを実行
go test -mod=readonly ./...

# コンテナイメージをビルド
docker buildx build --platform linux/amd64 --load -t byo-cli-agents:local .

# Antigravity CLI インストーラーのスモークテスト
docker run --rm --entrypoint /usr/local/bin/install-agy byo-cli-agents:local
```

### CI とイメージ公開

- **Pull Request および `main` へのプッシュ**では、`linux/amd64` イメージのビルド、Go テスト、CLI インストーラーの動作確認、リントチェック（`gofmt`, `go vet`, `shellcheck`）が自動実行されます。
- **リリース**は `main` ブランチのコミットに `vMAJOR.MINOR.PATCH` タグをプッシュすることで実行されます。GitHub Actions がリポジトリの `GITHUB_TOKEN` を使って `ghcr.io/antfrog/byo-cli-agents` にイメージを公開します。
- **メンテナー向けチェックリスト**:
  - `v*` タグの作成・更新権限はメンテナーのみに制限してください。
  - 初回公開後、GHCR パッケージを公開（public）に設定してください。
  - デプロイ時はワークフローサマリーに出力されるイメージダイジェスト（`@sha256:...`）で固定してください。

---

## ライセンス

このプロジェクトは [Apache License 2.0](LICENSE) の下で提供されています。商用利用・改変・再配布など自由にご利用いただけます。

役に立ったらコーヒーを一杯おごってもらえると嬉しいです。☕ もちろん完全に任意です！
