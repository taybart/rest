#!/usr/bin/env bash
# the dev server: reloads pages on changes, restarts rest when server.rest changes
exec run -w rest,mn,css,js rest -s -f . --dev
