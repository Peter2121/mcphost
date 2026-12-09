#!/bin/sh
# Usage: start-mcphost.sh <product>
# Example: start-mcphost.sh Sophos
#
# Runs the product analysis prompt with mcphost script mode. The prompt file
# uses ${env://PRODUCT}, ${env://RUN_DATE} and ${env://REPORT_FILE}, which are
# exported below.

PROMPT_FILE=/usr/local/etc/mcphost/prompt-product.txt

if [ $# -lt 1 ] || [ -z "$1" ]; then
	echo "Usage: $0 <product>" >&2
	exit 2
fi

PRODUCT=$1
RUN_DATE=$(date +%F_%H-%M-%S)
# File-name-safe product name: anything other than letters, digits, '-' and '_' becomes '_'.
PRODUCT_SLUG=$(printf '%s' "$PRODUCT" | tr -c 'A-Za-z0-9_-' '_')
REPORT_FILE="Rapport_Clients_${PRODUCT_SLUG}_${RUN_DATE}.md"
export PRODUCT RUN_DATE REPORT_FILE

exec /usr/local/sbin/mcphost script "$PROMPT_FILE" \
  --config /usr/local/etc/mcphost/mcp.json \
  --model 'anthropic/qwen4' \
  --max-tokens 58368 \
  --provider-url 'http://192.168.179.130:8080' --provider-api-key "${LLAMA_API_KEY}" \
  --compact
