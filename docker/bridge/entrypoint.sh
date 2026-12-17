#!/bin/bash
# Entrypoint for the headless Proton Mail Bridge image.
#
#   (no args)  serve Bridge non-interactively: IMAP on 127.0.0.1:1143 (STARTTLS)
#   init       interactive Bridge CLI on the same /data, for one-off sign-in
#   other      run that command as-is (debugging)
#
# Bridge stores its vault key in a keychain. Headless, that keychain is `pass`, backed
# by a passphrase-less GPG key; both are created under /data on first start and reused
# afterwards.
set -euo pipefail

BRIDGE_BIN=/usr/lib/protonmail/bridge/bridge

log() { echo "bridge-entrypoint: $*" >&2; }

init_keychain() {
	mkdir -p "$XDG_CONFIG_HOME" "$XDG_DATA_HOME" "$XDG_CACHE_HOME" "$GNUPGHOME" "$PASSWORD_STORE_DIR"
	chmod 700 "$GNUPGHOME"

	if ! gpg --batch --list-secret-keys --with-colons 2>/dev/null | grep -q '^sec'; then
		log "no GPG key in $GNUPGHOME; creating a passphrase-less key for the pass keychain"
		gpg --batch --pinentry-mode loopback --passphrase '' \
			--quick-gen-key 'Proton Mail Bridge keychain <bridge@localhost>' default default never
	fi

	if [[ ! -s "$PASSWORD_STORE_DIR/.gpg-id" ]]; then
		local fpr
		fpr=$(gpg --batch --list-secret-keys --with-colons | awk -F: '/^fpr:/ {print $10; exit}')
		log "initialising pass store in $PASSWORD_STORE_DIR for key $fpr"
		pass init "$fpr" >/dev/null
	fi
}

serve() {
	"$BRIDGE_BIN" --noninteractive --log-level "${BRIDGE_LOG_LEVEL:-info}" &
	local pid=$! stopping=0
	trap 'stopping=1; kill -TERM "$pid" 2>/dev/null || true' TERM INT

	local status=0
	# wait returns early (>128) when a trapped signal arrives; wait again for the exit.
	while kill -0 "$pid" 2>/dev/null; do
		wait "$pid" && status=0 || status=$?
	done
	if ((stopping)); then
		log "stopped on signal"
		exit 0
	fi
	exit "$status"
}

init_keychain

case "${1:-}" in
"")
	serve
	;;
init)
	shift
	exec "$BRIDGE_BIN" --cli "$@"
	;;
*)
	exec "$@"
	;;
esac
