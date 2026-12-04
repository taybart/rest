.PHONY: help dev build clean

help: ## list targets
	@grep -E '^[a-z]+:.*##' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-8s %s\n", $$1, $$2}'

dev: ## run the dev server (live reload)
	./dev.sh

build: ## export the static site to dist/
	rest -f . -e static

clean: ## remove dist/
	rm -rf dist
