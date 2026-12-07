#!/bin/sh
# Generate URL-safe hex secrets once; never overwrite a volume's credentials.
set -eu
umask 077
if [ -e .env ]; then
  echo '.env already exists; refusing to rotate credentials' >&2
  exit 1
fi
# noclobber avoids a race with a second initializer.
set -C
{
  for name in ADTECH_DB_ADMIN_PASSWORD ADTECH_TRADER_PASSWORD ADTECH_DELIVERY_PASSWORD ADTECH_BILLING_PASSWORD ADTECH_RECLAIMER_PASSWORD ADTECH_OUTBOX_PASSWORD ADTECH_INBOX_ADMIN_PASSWORD ADTECH_INBOX_PASSWORD ADTECH_HMAC_HEX; do
    value=$(openssl rand -hex 32)
    [ "${#value}" -eq 64 ]
    printf '%s=%s\n' "$name" "$value"
  done
} > .env
echo 'Created private .env for disposable preview.'
