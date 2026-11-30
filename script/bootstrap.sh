#!/bin/bash
CURDIR=$(cd $(dirname $0); pwd)
BinaryName=kubuddy
echo "$CURDIR/bin/${BinaryName}"
exec $CURDIR/bin/${BinaryName}