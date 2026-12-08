# agy-safety-hook

Antigravity CLI (`agy`) の `PreToolUse` フックです。Go の標準ライブラリだけで書いた単一のバイナリーです。
普段の操作は確認なしで通し、利用者の意図に反する高リスクの操作だけを判定役 (LLM) に回して文脈から判断させます。

判定の仕組み・設定・導入・確認の手順は [agy-safety-hook の運用](../../docs/agy-safety-hook-runbook.md) にあります。
