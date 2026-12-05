CTL := cd backend && go run ./cmd/ownbook-ctl

.PHONY: help setup doctor dev status fmt fmt-check lint typecheck test build config check deploy deploy-image deploy-down deploy-logs clean

help:
	@$(CTL) help

setup:
	@$(CTL) setup

doctor:
	@$(CTL) doctor

dev:
	@$(CTL) dev

status:
	@$(CTL) status

fmt:
	@$(CTL) fmt

fmt-check:
	@$(CTL) fmt-check

lint:
	@$(CTL) lint

typecheck:
	@$(CTL) typecheck

test:
	@$(CTL) test

build:
	@$(CTL) build

config:
	@$(CTL) config

check:
	@$(CTL) check

deploy:
	@$(CTL) deploy

deploy-image:
	@$(CTL) deploy-image

deploy-down:
	@$(CTL) deploy-down

deploy-logs:
	@$(CTL) deploy-logs

clean:
	@$(CTL) clean
