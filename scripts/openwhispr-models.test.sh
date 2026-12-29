#!/usr/bin/env bash
set -euo pipefail

script=${1:?Pass the path to openwhispr-models.sh.}
scratch=$(mktemp -d)
trap 'chmod -R u+w "$scratch"; rm -rf "$scratch"' EXIT

fail() {
  printf '%s\n' "$*" >&2
  exit 1
}

write_manifest() {
  jq -n \
    --arg generation "$1" \
    --arg source_url "file://$scratch/$2" \
    --arg whisper_sha256 "$3" \
    --arg cleanup_sha256 "$4" \
    --arg mmproj_sha256 "$mmproj" \
    --arg mtp_sha256 "$mtp" \
    --arg vad_sha256 "$vad" \
    '{
      generation: $generation,
      models: [
        {name: "whisper.bin", url: ($source_url + "/whisper.bin"), sha256: $whisper_sha256},
        {name: "cleanup.gguf", url: ($source_url + "/cleanup.gguf"), sha256: $cleanup_sha256},
        {name: "mmproj.gguf", url: ($source_url + "/mmproj.gguf"), sha256: $mmproj_sha256},
        {name: "mtp.gguf", url: ($source_url + "/mtp.gguf"), sha256: $mtp_sha256},
        {name: "vad.bin", url: ($source_url + "/vad.bin"), sha256: $vad_sha256}
      ]
    }' > "$scratch/$1.json"
}

prepare() {
  bash "$script" "$scratch/$1.json" "$state"
}

require_model() {
  local path=$1 expected=$2 checksum
  [[ -f "$path" ]] || fail "The model was not published at ${path#"$state"/}."
  checksum=$(sha256sum < "$path")
  [[ ${checksum%% *} == "$expected" ]] || fail "Incorrect model at ${path#"$state"/}."
  [[ $(stat -c '%a' -- "$path") == 440 ]] || fail "Expected a group-readable, read-only model at ${path#"$state"/}."
}

require_generation() {
  local generation=$1
  require_model "$state/$generation/whisper.bin" "$2"
  require_model "$state/$generation/cleanup.gguf" "$3"
  require_model "$state/$generation/mmproj.gguf" "$mmproj"
  require_model "$state/$generation/vad.bin" "$vad"
  require_model "$state/$generation/mtp.gguf" "$mtp"
}

require_permanent_failure() {
  local generation=$1 status=0
  prepare "$generation" > "$scratch/failure.log" 2>&1 || status=$?
  [[ $status == 65 ]] || fail "Expected exit 65 for generation $generation, got $status. $(<"$scratch/failure.log")"
  [[ ! -e "$state/$generation" ]] || fail "Failed generation $generation was published."
}

state="$scratch/state"
mkdir "$state" "$scratch/a" "$scratch/b"
printf 'Whisper A\n' > "$scratch/a/whisper.bin"
printf 'Cleanup A\n' > "$scratch/a/cleanup.gguf"
printf 'Whisper B\n' > "$scratch/b/whisper.bin"
printf 'Cleanup B\n' > "$scratch/b/cleanup.gguf"
printf 'Projector\n' > "$scratch/a/mmproj.gguf"
cp "$scratch/a/mmproj.gguf" "$scratch/b/mmproj.gguf"
printf 'Drafter\n' > "$scratch/a/mtp.gguf"
cp "$scratch/a/mtp.gguf" "$scratch/b/mtp.gguf"
printf 'VAD\n' > "$scratch/a/vad.bin"
cp "$scratch/a/vad.bin" "$scratch/b/vad.bin"
mmproj=5962464e313e88abae6c156ce0e1573250ecfeaba8055b1f2f08d5e808f6889e
mtp=a65c4c1ddc77a9940663f9af253c4ba9140a15e1272fef5ad7ce2a4d7d9cb55a
vad=08c48af87534bee3e62310bbc61b92f24bf8b0c39115218b92d5435f7ba64c33
a_whisper=7957bfc14f3b0107175e0e1d8400b222c879698977616ca4eee5aa3399907cbd
a_cleanup=34a85e68941646425b1acf69df9dafee0f8a985fdb9b67f0e0741aab930007cc
b_whisper=f01e7fd0a38ae52d925f601af5400f1adbb64a1df1e1b892f62d16b1562730b4
b_cleanup=c7935c3ea178b18c642ffe5ad320295e42cbe052326f52c5a09fbbc16d6ef82d

write_manifest a a "$a_whisper" "$a_cleanup"
status=0
prepare a || status=$?
require_generation a "$a_whisper" "$a_cleanup"
[[ $status == 0 ]] || fail "Expected exit 0 when publishing all five files, got $status."
echo 'Published five verified, read-only files.'

rm "$scratch/a/whisper.bin" "$scratch/a/cleanup.gguf" "$scratch/a/mmproj.gguf" "$scratch/a/mtp.gguf" "$scratch/a/vad.bin"
prepare a
require_generation a "$a_whisper" "$a_cleanup"
echo 'Reused a complete generation with all sources removed.'

write_manifest c b "$b_whisper" "$a_cleanup"
require_permanent_failure c
require_generation a "$a_whisper" "$a_cleanup"
echo 'Rejected a mismatched second model and preserved the previous generation.'

write_manifest b b "$b_whisper" "$b_cleanup"
mkdir "$state/.download.interrupted"
printf unfinished > "$state/.download.interrupted/cleanup.gguf"
prepare b
[[ ! -e "$state/.download.interrupted" ]] || fail "An interrupted download was not reclaimed."
require_generation b "$b_whisper" "$b_cleanup"

printf 'Corrupt drafter\n' > "$scratch/b/mtp.gguf"
write_manifest e b "$b_whisper" "$b_cleanup"
require_permanent_failure e
[[ $(<"$scratch/failure.log") == *"SHA-256 mismatch for mtp.gguf"* ]] || fail "Expected a drafter checksum failure."
require_generation b "$b_whisper" "$b_cleanup"
echo 'Rejected a corrupt drafter and preserved the previous generation.'

rm "$scratch/b/mtp.gguf"
write_manifest f b "$b_whisper" "$b_cleanup"
require_permanent_failure f
[[ $(<"$scratch/failure.log") == *"Could not download mtp.gguf"* ]] || fail "Expected a missing drafter failure."
require_generation b "$b_whisper" "$b_cleanup"
echo 'Rejected a missing drafter and preserved the previous generation.'

printf 'Drafter\n' > "$scratch/b/mtp.gguf"
rm "$scratch/b/mmproj.gguf"
write_manifest d b "$b_whisper" "$b_cleanup"
require_permanent_failure d
require_generation b "$b_whisper" "$b_cleanup"
echo 'Rejected a missing projector and preserved the previous generation.'

rm "$scratch/b/whisper.bin" "$scratch/b/cleanup.gguf" "$scratch/b/mtp.gguf" "$scratch/b/vad.bin"
prepare a
require_generation a "$a_whisper" "$a_cleanup"
require_generation b "$b_whisper" "$b_cleanup"
echo 'Returned to the old generation with all sources removed.'
