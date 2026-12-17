#!/usr/bin/env bash
set -euo pipefail
# slate-build.service の Conflicts/Before が両ランタイムの停止完了を待つ。
systemctl start slate-build.service
systemctl start slate.service slate-run.service
