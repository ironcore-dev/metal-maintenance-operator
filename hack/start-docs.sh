#!/bin/sh
set -eu

npm ci
exec npm run docs:dev -- --host 0.0.0.0
