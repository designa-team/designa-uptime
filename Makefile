SHELL := /bin/bash
export AWS_REGION ?= mx-central-1
export AWS_PROFILE ?= designa
.PHONY: all build cli test fmt validate init plan seed test-web
all: cli build
cli:
	go build -buildvcs=false -trimpath -o monitor ./cmd/cli
build:
	mkdir -p build
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -buildvcs=false -trimpath -tags lambda.norpc -ldflags="-s -w" -o build/bootstrap ./cmd/monitor
	cd build && touch -t 202001010000 bootstrap && zip -Xq monitor.zip bootstrap
test:
	go test -race ./...
	go vet ./...
	python3 -B -m unittest discover -s tests
test-web:
	node --test tests/web/monitor.test.cjs
fmt:
	go fmt ./...
	terraform -chdir=terraform fmt -recursive
validate: build
	terraform -chdir=terraform fmt -check -recursive
	terraform -chdir=terraform validate
init:
	terraform -chdir=terraform/bootstrap init
	terraform -chdir=terraform init -backend-config="bucket=$$(terraform -chdir=terraform/bootstrap output -raw bucket_name)"
plan: build
	terraform -chdir=terraform plan -out=../build/deploy.tfplan
seed: cli
	./monitor sites seed
