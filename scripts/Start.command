#!/bin/sh
cd "$(dirname "$0")" || exit 1
./wt-scrcpy -open
result=$?
if [ "$result" -ne 0 ]; then
  printf '\nPress Enter to close / 按回车关闭窗口 '
  read -r answer
fi
exit "$result"
