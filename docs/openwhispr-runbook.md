# OpenWhispr の推論サービス

Windows の OpenWhispr から、専用 Tailscale Service 経由で文字起こしと整形を利用します。
録音・ホットキー・貼り付けはクライアントが担当します。
推論ホストは起動時に文字起こし用の Whisper Large v3 Q5_0 と、整形と質問応答を兼ねる Qwen3.5-9B の Heretic 版を読み込みます。どちらもアイドル時にメモリーから解放しません。
Qwen は思考モードを既定で無効にしています。内蔵の MTP ヘッドが最大 6 トークンを下書きし、本体がまとめて検証します。

## 適用前の確認

モデルの取得元と SHA-256 は `hosts/jupiter/openwhispr.nix` で宣言します。
文字起こしを Self-Hosted に切り替える前に、Windows で選択中の Whisper ファイルが宣言と同じ SHA-256 であることを確認してください。
整形には [DavidAU の The Defiant Fable](https://huggingface.co/DavidAU/Qwen3.5-9B-The-Defiant-Fable-Uncensored-Heretic-NEO-IMATRIX-MAX-MTP-GGUF) の `MTP-Q4_K_M.gguf` で終わるファイルと、同じ配布元の BF16 画像プロジェクターを使います。
このモデルは Qwen3.5-9B を追加学習し、Heretic で回答の拒否を減らした派生版です。質問によっては回答を拒否することがあります。
MTP ヘッドはモデル本体に含まれます。別の下書き用ファイルは不要です。
モデルと画像プロジェクターの版は固定し、自動更新の対象から外しています。
推論エンジンは通常の Nixpkgs 更新に従います。

一致する公開版がない場合は、Windows の原本を import 用領域へコピーします。
原本の SHA-256 をモデル定義の `sha256` と import ファイル名の両方へ設定し、URL をそのファイルの `file://` URL に変更します。
import 用領域は `/var/lib/openwhispr-model-import/`、ファイル名は期待する SHA-256 とします。
領域は root 所有・モード 0700 とし、原本を完成世代へ直接配置しないでください。
再インストール時には、Nix の適用前に Windows の原本から同じ import 元を復元します。

Tailscale 管理用リポジトリーの `services.json` で `svc:openwhispr` の TCP 443 を登録します。
Nix の適用でホストから広告した後、そのリポジトリーの承認スクリプトでホストを承認します。
承認後も専用 HTTPS に接続できない場合は、公開サービスを再起動して再広告します。

```console
sudo systemctl restart openwhispr-serve
```

ホスト共用の HTTPS エンドポイントや Funnel は使用しません。

## 起動と状態確認

`openwhispr-models` がモデルの取得・SHA-256 照合を行います。
ディスクへの書き出しを完了してから、2 つのモデルと画像プロジェクターを完成世代として一括配置します。
完成世代は `/var/lib/openwhispr-models/` に保持し、推論ユーザーには読み取りだけを許可します。
モデル本体は Nix のシステム依存と公開バイナリキャッシュに含めません。
初回取得には配布元への接続、または事前の原本 import が必要です。
完成世代がある通常の再起動では、モデルを取得し直しません。

```console
sudo systemctl status openwhispr-models openwhispr-whisper openwhispr-cleanup openwhispr-serve
sudo journalctl -u openwhispr-models -u openwhispr-whisper -u openwhispr-cleanup -b
```

取得は暫定で最大 2 時間、推論サーバーの準備完了待ちは最大 10 分です。
推論サーバーの起動上限は 11 分とし、準備待ちを先に打ち切らないようにします。
初回配備では転送・検証・モデルの読み込みが終わるまで利用できず、設定適用のコマンドもその完了を待ちます。
モデル定義を更新する場合も、その間は Windows のローカル構成を利用してください。

```console
curl --fail http://127.0.0.1:8178/health
curl --fail http://127.0.0.1:8179/health
```

整形サービスは起動時に `/health` の応答を確認した後、初回の待ち時間を短くするために、固定の例文を 1 回だけ整形します。
この処理には最大 30 秒かかります。例文の整形に失敗してもサービスは起動します。

両 API が HTTP 200 と `{"status":"ok"}` を返すことを確認します。
整形サービスの `/health` だけでは、下書き生成が有効かどうかは分かりません。
MTP が有効かは、次のコマンドが `true` を返すことで確認します。

```console
curl --fail http://127.0.0.1:8179/slots | jq '.[0].speculative'
```

文字起こしと整形は別々に再起動でき、公開設定はその再起動に連動して削除しません。

## Windows の接続と切り替え

Service の登録・承認後に、Windows から到達する専用 HTTPS の完全修飾ドメイン名を確認します。
Transcription の Self-Hosted URL は専用 URL の末尾に `/stt/v1` を付け、モデル欄を `large-q5` にします。
Dictation Cleanup の Self-Hosted URL は末尾を `/llm/v1` とし、モデル欄を `qwen35` にします。
アプリがそれぞれ `/audio/transcriptions` と `/chat/completions` を追加します。

Cherry Studio でも同じ `/llm/v1` を使います。モデル一覧に `qwen35` がなければ、モデル ID に `qwen35` を入力して手動で追加します。
画像を送るには、モデル設定で画像入力（Vision）を有効にしてください。サーバーは OpenAI 互換 API の `image_url` 形式で画像を受け取ります。

既存の `gemma-4-e4b` はそのまま使えます。モデル一覧や応答にこの互換名が表示されても、`qwen35` と同じ Qwen が応答します。

切り替え前にローカル設定を控え、短い日本語と辞書語・固有名詞を含む長めの発話で出力と所要時間を記録します。
専用 URL への直接の API 確認後、通常のホットキーで録音から貼り付けまで確認してください。
言語の自動判定・固定指定、辞書、整形指示を維持し、初回・連続利用・間を空けた後を比較します。
接続テストだけでは、文字起こし・整形・貼り付けの確認には代えられません。
両モデルの同時稼働時に、起動ログで Radeon の Vulkan 利用も確認します。
Qwen のコンテキスト上限は 32,768 トークンです。システム指示・会話履歴・画像・応答をすべて含めた上限です。

ホストと Tailscale の再起動後も追加の接続操作なく入力できることを確認します。
最後に両設定を控えたローカル構成へ戻し、Windows 単体でも入力できることを確認してください。
すべての確認に合格した場合は両設定を Self-Hosted に戻して利用し、不合格の場合は両設定をローカル構成のままにします。
ホスト停止・ネットワーク切断時の自動フォールバックはありません。
その場合は文字起こしと整形の両設定をローカル構成へ戻します。Windows のモデル原本は削除しません。

## 取得失敗と切り戻し

通信の一時失敗は自動で再試行します。
SHA-256 不一致やローカル原本の欠落は終了コード 65 で停止し、同じファイルを繰り返し取得しません。
ログの取得元・期待ハッシュ・実測ハッシュを照合し、正しい原本を復元するか、原本と照合した Nix の宣言を訂正してから再開します。
Nix の宣言を変更した場合は、リポジトリールートから設定を再適用します。

```console
nh os switch
```

破損したコピーに期待ハッシュを合わせないでください。

原本のファイルだけを復元し、宣言を変更していない場合は準備サービスを再起動します。

```console
sudo systemctl restart openwhispr-models
```

準備に成功すると両推論サービスも起動します。
失敗した取得は旧完成世代を変更しません。
モデル定義を含む以前の NixOS 世代へ戻すと、その世代に対応する保存済みモデルを再利用します。
切り戻しに備え、必要な NixOS 世代とモデル世代を一緒に保持してください。
