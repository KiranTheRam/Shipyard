#!/usr/bin/env sh
set -eu

APP_NAME="shipyard"
INSTALL_DIR="${INSTALL_DIR:-"$HOME/.local/bin"}"
CONFIG_ROOT="${XDG_CONFIG_HOME:-"$HOME/.config"}"
CONFIG_DIR="$CONFIG_ROOT/shipyard"
CONFIG_FILE="$CONFIG_DIR/shipyard.yaml"
RUN_DIR="$(pwd)"
LOCAL_CONFIG="$RUN_DIR/shipyard.yaml"

script_dir() {
	dirname "$0"
}

confirm() {
	prompt="$1"
	if [ ! -t 0 ]; then
		return 1
	fi

	printf "%s [y/N] " "$prompt"
	read -r answer
	case "$answer" in
		y | Y | yes | YES) return 0 ;;
		*) return 1 ;;
	esac
}

require_command() {
	if ! command -v "$1" >/dev/null 2>&1; then
		printf "install: required command not found: %s\n" "$1" >&2
		exit 1
	fi
}

profile_file() {
	case "${SHELL:-}" in
		*zsh) printf "%s\n" "$HOME/.zshrc" ;;
		*bash) printf "%s\n" "$HOME/.bashrc" ;;
		*) printf "%s\n" "$HOME/.profile" ;;
	esac
}

offer_path_update() {
	profile="$(profile_file)"
	line="export PATH=\"$INSTALL_DIR:\$PATH\""

	if [ -f "$profile" ] && grep -F "$INSTALL_DIR" "$profile" >/dev/null 2>&1; then
		printf "Note: %s is configured in %s but is not on PATH in this shell.\n" "$INSTALL_DIR" "$profile"
		printf "Open a new shell or source %s before running '%s'.\n" "$profile" "$APP_NAME"
		return
	fi

	printf "Note: %s is not currently on PATH.\n" "$INSTALL_DIR"
	if confirm "Add it to $profile so '$APP_NAME' can run from anywhere?"; then
		mkdir -p "$(dirname "$profile")"
		printf "\n# Shipyard\n%s\n" "$line" >>"$profile"
		printf "Added PATH update to %s\n" "$profile"
		printf "Open a new shell or run: . %s\n" "$profile"
	else
		printf "Add this to your shell profile to run '%s' from anywhere:\n" "$APP_NAME"
		printf "  %s\n" "$line"
	fi
}

require_command go

SCRIPT_DIR="$(cd "$(script_dir)" && pwd)"
TMP_BINARY="$(mktemp "${TMPDIR:-/tmp}/shipyard-install.XXXXXX")"
trap 'rm -f "$TMP_BINARY"' EXIT INT TERM

printf "Building %s...\n" "$APP_NAME"
(
	cd "$SCRIPT_DIR"
	go build -o "$TMP_BINARY" .
)

mkdir -p "$INSTALL_DIR"
cp "$TMP_BINARY" "$INSTALL_DIR/$APP_NAME"
chmod 755 "$INSTALL_DIR/$APP_NAME"

printf "Installed %s to %s\n" "$APP_NAME" "$INSTALL_DIR/$APP_NAME"

case ":$PATH:" in
	*":$INSTALL_DIR:"*) ;;
	*) offer_path_update ;;
esac

if [ -f "$LOCAL_CONFIG" ]; then
	if [ "$LOCAL_CONFIG" = "$CONFIG_FILE" ]; then
		printf "Config is already at %s\n" "$CONFIG_FILE"
	elif [ -f "$CONFIG_FILE" ]; then
		if confirm "Found $LOCAL_CONFIG. Overwrite $CONFIG_FILE for global access?"; then
			mkdir -p "$CONFIG_DIR"
			cp "$LOCAL_CONFIG" "$CONFIG_FILE"
			chmod 644 "$CONFIG_FILE"
			printf "Copied config to %s\n" "$CONFIG_FILE"
		else
			printf "Left existing global config unchanged at %s\n" "$CONFIG_FILE"
		fi
	elif confirm "Found $LOCAL_CONFIG. Copy it to $CONFIG_FILE for global access?"; then
		mkdir -p "$CONFIG_DIR"
		cp "$LOCAL_CONFIG" "$CONFIG_FILE"
		chmod 644 "$CONFIG_FILE"
		printf "Copied config to %s\n" "$CONFIG_FILE"
	else
		printf "Skipped global config copy.\n"
	fi
else
	printf "No shipyard.yaml found in %s; global config copy skipped.\n" "$RUN_DIR"
fi

printf "Run with: %s\n" "$APP_NAME"
