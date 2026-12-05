#!/usr/bin/env bash
# Measures generation speed (completion tokens per second) with fixed prompts against an OpenAI-compatible endpoint.
# Usage: run.sh <label> <base_url> <model> [api_key]    e.g. run.sh gpu https://127.0.0.1:8443 gemma4 sk-...
#        run.sh compare                                  prints the CPU/GPU table from results.csv
# Run once with the model on CPU (label "cpu") and once on GPU (label "gpu"), same machine, same model, same prompts.
set -euo pipefail
dir=$(cd "$(dirname "$0")" && pwd)
out="$dir/results.csv"

if [ "${1:-}" = compare ]; then
  awk -F, 'NR>1 { t[$1]+=$3; s[$1]+=$4; n[$1]++ }
    END { for (l in n) printf "%-6s runs=%d  tokens/s=%.1f\n", l, n[l], t[l]/s[l] }' "$out"
  exit 0
fi

label=${1:?label (cpu|gpu)}; base=${2:?base url}; model=${3:?model}; key=${4:-}
for tool in curl jq bc; do
  command -v "$tool" >/dev/null || { echo "$tool wird benötigt" >&2; exit 2; }
done
[ -f "$out" ] || echo "label,prompt,completion_tokens,seconds" >"$out"
prompts=(
  "Erkläre in etwa 200 Wörtern, wie ein Transformer-Modell Text erzeugt."
  "Schreibe eine Python-Funktion, die eine Liste von Zahlen sortiert, und erkläre sie."
  "Fasse die Vor- und Nachteile lokaler Sprachmodelle gegenüber Cloud-Diensten zusammen."
)
auth=()
[ -n "$key" ] && auth=(-H "Authorization: Bearer $key")

ask() {
  curl -ksf "${auth[@]}" -H 'Content-Type: application/json' "$base/v1/chat/completions" -d "$1"
}

# the first request loads the model and warms the GPU; it is not recorded
warm=$(jq -n --arg m "$model" '{model:$m,max_tokens:8,messages:[{role:"user",content:"Hallo"}]}')
ask "$warm" >/dev/null || { echo "Endpunkt nicht erreichbar oder Modell nicht bereit" >&2; exit 1; }

i=0
for p in "${prompts[@]}"; do
  i=$((i + 1))
  body=$(jq -n --arg m "$model" --arg p "$p" '{model:$m,max_tokens:256,temperature:0,messages:[{role:"user",content:$p}]}')
  start=$(date +%s.%N)
  resp=$(ask "$body")
  secs=$(echo "$(date +%s.%N) - $start" | bc -l)
  tokens=$(jq -r '.usage.completion_tokens // 0' <<<"$resp")
  echo "$label,$i,$tokens,$secs" >>"$out"
  printf '%s prompt %d: %s Tokens in %.1f s\n' "$label" "$i" "$tokens" "$secs"
done
