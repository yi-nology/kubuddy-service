#!/bin/bash
CURDIR=$(cd $(dirname $0); pwd)
BinaryName=kuboard
echo "$CURDIR/bin/${BinaryName}"
exec $CURDIR/bin/${BinaryName}