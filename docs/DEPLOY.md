# ミニPCのセットアップと公開手順

## 0. 最短セットアップ（Windows ミニPC）

Go のビルド環境は不要。管理者 PowerShell で次を実行すると、ffmpeg と cloudflared の導入、
最新リリースの smashrate.exe のダウンロード、設定ファイルの雛形作成、ログオン時起動の
タスク登録、日次バックアップのタスク登録まで一度に行う。

```powershell
Set-ExecutionPolicy -Scope Process Bypass -Force
irm https://github.com/aTeNa0001/smashrate/releases/latest/download/setup.ps1 | iex
```

GitHub Release を使わず、ミニPC上でソースから直接ビルドする場合（Go と Git も自動で入る。
同じ行をもう一度実行すると最新ソースに更新して再ビルド）:

```powershell
Set-ExecutionPolicy -Scope Process Bypass -Force
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/aTeNa0001/smashrate/main/deploy/setup.ps1))) -FromSource
```

インストール先は `C:\smashrate`（ソースは `C:\smashrate\src`）。終わったら `C:\smashrate\smashrate.toml` を編集して、
`schtasks /End /TN smashrate; schtasks /Run /TN smashrate` で再起動する。
起動がブロックされる場合は Windows セキュリティの Smart App Control をオフにする。

以下は公開（外から使う）ための追加手順。

# 公開手順: Cloudflare Tunnel + Access + 簡易ログイン

ミニPC上の `smashrate serve`（localhost:8080）を、ポート開放なしで `https://smash.example.com` として公開し、
Cloudflare Access でメンバーだけに絞り、さらにアプリ側のログインで記録・削除を守る構成。追加費用はゼロ
（ドメインは既存のものを Cloudflare に載せてある前提）。

## 1. アプリ側の設定（smashrate.toml）

```toml
[server]
addr = "127.0.0.1:8080"          # LAN からの直接アクセスを閉じ、トンネル経由だけにする
base_url = "https://smash.example.com"

[server.auth]
password = "長めのパスワード"        # 空なら無効。記録・編集・削除に必要
api_token = "ランダムな文字列"       # スクリプトから API を叩くとき用（任意）
read_requires_login = false       # true にすると閲覧にもログインが要る
trust_cloudflare_access = true    # Access でサインイン済みの人はログイン不要にする
```

`trust_cloudflare_access` は、Access を通ったリクエストに Cloudflare が付ける
`Cf-Access-Authenticated-User-Email` ヘッダを信用する設定です。`addr` を `127.0.0.1:8080` にして
トンネル以外から届かないようにしてから有効にしてください（LAN から直接叩けるとヘッダを偽装できるため）。
家の中からも `https://smash.example.com` で開けば同じ経路になります。

## 2. Cloudflare 側（Terraform で一括）

トンネル・ingress・DNS・Access のアプリとポリシーをまとめて `deploy/terraform/` で作ります。
メンバーの追加は tfvars のメール一覧に足して `terraform apply` するだけ。別のミニPCのトンネルも
同じアカウントなので、同じ要領で管理に載せられます。

手元の PC（Terraform が入っている方）で:

1. Cloudflare ダッシュボード → My Profile → API Tokens → Create Token → Custom token。権限は
   Account: `Cloudflare Tunnel: Edit`、`Access: Apps and Policies: Edit`、
   `Access: Organizations, Identity Providers, and Groups: Edit`、Zone: `DNS: Edit`（対象ゾーンはそのドメイン）。
2. `deploy/terraform/terraform.tfvars.example` を `terraform.tfvars` にコピーして埋める
   （account_id はダッシュボード URL の `dash.cloudflare.com/<ここ>`、zone_id はドメインの Overview 右側）。
   Zero Trust → Settings → Authentication に既に One-time PIN があれば `create_otp_idp = false`。
3. 実行:

   ```powershell
   cd deploy\terraform
   terraform init
   terraform apply            # 9 リソース。yes で作成
   terraform output -raw tunnel_token
   ```

4. 出てきたトークンをミニPCの管理者 PowerShell で:

   ```powershell
   cloudflared service install <tunnel_token>
   Get-Service cloudflared     # Running
   ```

   ingress（どのホスト名をどのポートへ流すか）は Cloudflare 側に保存されるので、ミニPCに
   `config.yml` は要りません。これで 3（Access）と 4b の DNS・Access 設定も済んでいます。

手で作りたい場合だけ、以下 2b と 3 の手順を使ってください。

### 2b. cloudflared（手動）

既に別のミニPCで使っているアカウントをそのまま使います。トンネルはアカウント内に何本でも作れます。

```powershell
winget install Cloudflare.cloudflared
cloudflared tunnel login                     # ブラウザでドメインを選ぶ
cloudflared tunnel create smashrate          # <TUNNEL-ID> と credentials JSON ができる
cloudflared tunnel route dns smashrate smash.example.com
```

`deploy\cloudflared.config.yml` を `%USERPROFILE%\.cloudflared\config.yml` にコピーして
`<TUNNEL-ID>` とホスト名を書き換え、動作確認してからサービス化します。

```powershell
cloudflared tunnel run smashrate             # 動作確認
cloudflared service install                  # Windows サービスとして常駐
```

## 3. Access でメンバー制限（手動。Terraform を使ったなら済んでいる）

Cloudflare ダッシュボード → Zero Trust → Access → Applications → Add an application → Self-hosted。

- Application domain: `smash.example.com`
- Identity providers: One-time PIN（メール）だけでも十分。Google ログインも無料。
- Policy: Allow, Include → Emails（メンバーのアドレスを列挙）か Email domain。

これで URL を開くとまず Cloudflare のサインイン画面が出て、通った人だけがアプリに到達します。
Slack の通知リンクも `base_url` が https になっているのでそのまま踏めます。

## 4. smashrate の常駐とバックアップ

```powershell
go build -o smashrate.exe ./cmd/smashrate
powershell -ExecutionPolicy Bypass -File deploy\install-task.ps1    # ログオン時に serve、落ちたら再起動
copy deploy\backup.ps1 C:\smashrate\    # smashrate.exe と同じフォルダーに置く（そこを基準に動く）
schtasks /Create /TN smashrate-backup /SC DAILY /ST 04:00 /TR "powershell -NoProfile -ExecutionPolicy Bypass -File C:\smashrate\backup.ps1"
```

バックアップは `smashrate.exe backup` が、稼働中でも整合した 1 ファイル（`data\backup\smashrate-YYYYMMDD.db`、30 日分）を書き、
結果を `data\backup\backup.log` に追記する。失敗するとタスクの結果が 1 になる。
復元は serve を止め、そのファイルを `data\smashrate.db` に置き換え、古い `smashrate.db-wal` / `-shm` を消してから起動する。

## 4b. リモート保守（オフィスのミニPCに外から入る）

同じトンネルに SSH と RDP を相乗りさせる。社内ネットワークには何も開けず、Access のサインインを
通った人だけが入れる。追加費用なし。

**SSH（PowerShell が開く。更新・doctor・ログ確認はこれで足りる）**

```powershell
# ミニPC（管理者 PowerShell、1 回だけ）
powershell -ExecutionPolicy Bypass -File C:\smashrate\src\deploy\enable-ssh.ps1
# 手動構成のときだけ: config.yml に ssh.smash.example.com → ssh://localhost:22 を追加（deploy/cloudflared.config.yml 参照）
cloudflared tunnel route dns smashrate ssh.smash.example.com
Restart-Service cloudflared
```

Terraform 構成なら ssh ホストの DNS と Access（`admin_emails` だけ許可）は作成済み。手動なら
Cloudflare ダッシュボードで Access アプリケーションを `ssh.smash.example.com` にも作る（自分のメールだけ許可）。
手元の PC では cloudflared を入れて `~/.ssh/config` に:

```
Host smash-pc
  HostName ssh.smash.example.com
  User <ミニPCのユーザー名>
  ProxyCommand cloudflared access ssh --hostname %h
```

`ssh smash-pc` でブラウザのサインインが開き、通ると PowerShell が出る。よく使う操作:

```powershell
cd C:\smashrate; .\smashrate.exe doctor
Get-Content data\smashrate.log -Tail 50
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/aTeNa0001/smashrate/main/deploy/setup.ps1))) -FromSource
schtasks /End /TN smashrate; schtasks /Run /TN smashrate
```

**RDP（画面が要るとき。Windows Pro のみ）**

ミニPCで「設定 → システム → リモート デスクトップ → オン」にし、config.yml に
`rdp.smash.example.com → rdp://localhost:3389` を追加して DNS ルートと Access ポリシーを作る。
手元では `cloudflared access rdp --hostname rdp.smash.example.com --url rdp://localhost:3390` を
起動したまま、リモートデスクトップ接続で `localhost:3390` に繋ぐ。Home の場合は Chrome リモート デスクトップで代用。

## 5. 確認

1. `https://smash.example.com/healthz` が `ok` を返す（Access のサインイン後）。
2. ランキングが見える。右上に「ログイン」が出る（`trust_cloudflare_access = true` なら出ない）。
3. 手動記録を試し、ログインを求められる／Access 経由なら通ることを確認。
4. `curl -H "Authorization: Bearer <api_token>" -X POST https://smash.example.com/api/matches -d '{...}'` が 201 を返す。

## 守られ方のまとめ

| 経路 | 閲覧 | 記録・削除 |
|---|---|---|
| トンネル経由・Access サインイン済み | 可 | 可（`trust_cloudflare_access` が true のとき。false ならパスワード） |
| トンネル経由・未サインイン | Access が遮断 | Access が遮断 |
| LAN から 8080 直接 | `addr` を 127.0.0.1 にしていれば不可 | 不可 |
| スクリプト（API） | 可 | `Authorization: Bearer <api_token>` |
