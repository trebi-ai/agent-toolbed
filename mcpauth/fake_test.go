package mcpauth

import (
	"testing"

	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
)

// fakeSecurity installs a fake security program that keeps items in
// $FAKE_DIR/security.items and logs its argv in $FAKE_DIR/security.log.
func fakeSecurity(t *testing.T) *fakebin.Dir {
	t.Helper()
	bin := fakebin.New(t)
	bin.Program("security", fakeSecurityBody)
	return bin
}

const fakeSecurityBody = `
LOG="$FAKE_DIR/security.log"
ITEMS="$FAKE_DIR/security.items"
printf '%s\n' "$*" >> "$LOG"
put_item() {
  tmp="$ITEMS.tmp.$$"
  : > "$tmp"
  if [ -f "$ITEMS" ]; then
    while IFS='|' read -r s a v; do
      if [ "$s" = "$1" ] && [ "$a" = "$2" ]; then continue; fi
      printf '%s|%s|%s\n' "$s" "$a" "$v" >> "$tmp"
    done < "$ITEMS"
  fi
  printf '%s|%s|%s\n' "$1" "$2" "$3" >> "$tmp"
  /bin/mv "$tmp" "$ITEMS"
}
del_item() {
  tmp="$ITEMS.tmp.$$"
  : > "$tmp"
  found=0
  if [ -f "$ITEMS" ]; then
    while IFS='|' read -r s a v; do
      if [ "$s" = "$1" ] && [ "$a" = "$2" ]; then found=1; continue; fi
      printf '%s|%s|%s\n' "$s" "$a" "$v" >> "$tmp"
    done < "$ITEMS"
  fi
  if [ "$found" = 0 ]; then
    echo "security: The specified item could not be found in the keychain." >&2
    exit 44
  fi
  /bin/mv "$tmp" "$ITEMS"
}
if [ "$1" = "-i" ]; then
  IFS= read -r line
  rest=${line#add-generic-password -U -s }
  service=${rest%% -a *}
  rest=${rest#* -a }
  account=${rest%% -w *}
  value=${rest#* -w }
  put_item "$service" "$account" "$value"
  exit 0
fi
if [ "$1" = "find-generic-password" ]; then
  service=$3
  account=$5
  if [ -f "$ITEMS" ]; then
    while IFS='|' read -r s a v; do
      if [ "$s" = "$service" ] && [ "$a" = "$account" ]; then
        printf '%s\n' "$v"
        exit 0
      fi
    done < "$ITEMS"
  fi
  echo "security: SecKeychainSearchCopyNext: The specified item could not be found in the keychain." >&2
  exit 44
fi
if [ "$1" = "delete-generic-password" ]; then
  del_item "$3" "$5"
  exit 0
fi
exit 1
`

// fakeSecretTool installs a fake secret-tool program that keeps items in
// $FAKE_DIR/secret-tool.items.
func fakeSecretTool(t *testing.T) *fakebin.Dir {
	t.Helper()
	bin := fakebin.New(t)
	bin.Program("secret-tool", fakeSecretToolBody)
	return bin
}

const fakeSecretToolBody = `
ITEMS="$FAKE_DIR/secret-tool.items"
put_item() {
  tmp="$ITEMS.tmp.$$"
  : > "$tmp"
  if [ -f "$ITEMS" ]; then
    while IFS='|' read -r s a v; do
      if [ "$s" = "$1" ] && [ "$a" = "$2" ]; then continue; fi
      printf '%s|%s|%s\n' "$s" "$a" "$v" >> "$tmp"
    done < "$ITEMS"
  fi
  printf '%s|%s|%s\n' "$1" "$2" "$3" >> "$tmp"
  /bin/mv "$tmp" "$ITEMS"
}
case "$1" in
store)
  value=$(/bin/cat)
  put_item "$4" "$6" "$value"
  exit 0
  ;;
lookup)
  if [ -f "$ITEMS" ]; then
    while IFS='|' read -r s a v; do
      if [ "$s" = "$3" ] && [ "$a" = "$5" ]; then
        printf '%s\n' "$v"
        exit 0
      fi
    done < "$ITEMS"
  fi
  echo "No such secret" >&2
  exit 1
  ;;
clear)
  tmp="$ITEMS.tmp.$$"
  : > "$tmp"
  found=0
  if [ -f "$ITEMS" ]; then
    while IFS='|' read -r s a v; do
      if [ "$s" = "$3" ] && [ "$a" = "$5" ]; then found=1; continue; fi
      printf '%s|%s|%s\n' "$s" "$a" "$v" >> "$tmp"
    done < "$ITEMS"
  fi
  if [ "$found" = 0 ]; then exit 1; fi
  /bin/mv "$tmp" "$ITEMS"
  exit 0
  ;;
esac
exit 1
`

func fakeFails(t *testing.T, name string) *fakebin.Dir {
	t.Helper()
	bin := fakebin.New(t)
	bin.Program(name, "exit 1")
	return bin
}
