#!/usr/bin/env bash
set -Eeuo pipefail
{
  flock -x 1
  cat
  printf '\n%s\n' '---'
} >>/acceptance/out/notify.log
