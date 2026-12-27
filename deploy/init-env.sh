#!/bin/sh
# Creates .env with random secrets, once.
cd "$(dirname "$0")/.." || exit 1
[ -f .env ] && { echo ".env already exists"; exit 0; }
r() { head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n'; }
umask 077
printf 'POSTGRES_PASSWORD=%s\nAUTH_SECRET=%s\nINTERNAL_TOKEN=%s\nGRAFANA_PASSWORD=%s\n' "$(r)" "$(r)" "$(r)" "$(r)" > .env
echo "wrote .env"
