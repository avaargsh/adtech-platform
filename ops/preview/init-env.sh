#!/bin/sh
# Generate URL-safe hex secrets once; never overwrite a volume's credentials.
set -eu
umask 077
if [ -e .env ] || [ -L .env ]; then
  echo '.env already exists; refusing to rotate credentials' >&2
  exit 1
fi
# Generate the entire private file before publication. A same-directory
# hard link publishes it atomically without overwriting another initializer.
tmp=$(mktemp ./.env.tmp.XXXXXXXXXX)
trap 'rm -f "$tmp"' 0
trap 'exit 1' HUP INT TERM
{
  for name in ADTECH_DB_ADMIN_PASSWORD ADTECH_TRADER_PASSWORD ADTECH_DELIVERY_PASSWORD ADTECH_BILLING_PASSWORD ADTECH_RECLAIMER_PASSWORD ADTECH_OUTBOX_PASSWORD ADTECH_INBOX_ADMIN_PASSWORD ADTECH_INBOX_PASSWORD ADTECH_HMAC_HEX ADTECH_CONFIG_ADMIN_PASSWORD ADTECH_HISTORY_PASSWORD ADTECH_INSTALLER_PASSWORD ADTECH_VERIFIER_PASSWORD ADTECH_PROJECTOR_PASSWORD ADTECH_AUDITOR_PASSWORD ADTECH_WRITER_PASSWORD ADTECH_READER_PASSWORD ADTECH_PUBLISHER_PASSWORD ADTECH_CONTROLLER_PASSWORD ADTECH_RUNTIME_WRITER_PASSWORD ADTECH_RUNTIME_READER_PASSWORD ADTECH_ACK_PASSWORD ADTECH_ACTIVATOR_PASSWORD; do
    if ! value=$(openssl rand -hex 32); then
      echo 'Could not generate preview credentials; .env was not created' >&2
      exit 1
    fi
    case "$value" in
      *[!0123456789abcdef]*) echo 'Invalid preview credential output' >&2; exit 1 ;;
    esac
    if [ "${#value}" -ne 64 ]; then
      echo 'Invalid preview credential length' >&2
      exit 1
    fi
    printf '%s=%s\n' "$name" "$value"
  done
} > "$tmp"
if [ -e .env ] || [ -L .env ] || ! ln "$tmp" .env 2>/dev/null || ! [ "$tmp" -ef .env ]; then
  echo 'Could not publish .env without overwriting an existing path' >&2
  exit 1
fi
echo 'Created private .env for disposable preview.'
