.DEFAULT_GOAL := help

PODMAN ?= podman
GO ?= go
ANSIBLE_PLAYBOOK ?= ansible-playbook
VPS_INVENTORY ?= deploy/inventory.example.yml
VPS_GOARCH ?= amd64
ANSIBLE_ARGS ?=
VPS_BINARY := $(CURDIR)/dist/macunaima
# Ansible imports the deprecated DSA implementation even when SSH uses another key type.
ANSIBLE_WARNING_FILTER := ignore:DSA is deprecated and support will be removed in a future release.:Warning:ansible._internal._ssh._ssh_agent
RUN_ANSIBLE = PYTHONWARNINGS="$${PYTHONWARNINGS:+$$PYTHONWARNINGS,}$(ANSIBLE_WARNING_FILTER)" $(ANSIBLE_PLAYBOOK)

.PHONY: help local-up local-status local-logs local-down test vps-build vps-provision vps-deploy vps-check

help:
	@printf '%s\n' \
	  'make local-up        Compila e inicia o bot e o PostgreSQL com Podman' \
	  'make local-status    Mostra o estado dos contêineres locais' \
	  'make local-logs      Acompanha os logs do ambiente local' \
	  'make local-down      Encerra o ambiente local e preserva o volume' \
	  'make test            Executa os testes Go' \
	  'make vps-build       Compila o binário Linux para a VPS' \
	  'make vps-provision   Aplica a configuração da VPS com Ansible' \
	  'make vps-deploy      Compila, provisiona, publica e verifica a URL pública' \
	  'make vps-check       Verifica a autenticação do painel pelo HTTPS público'

local-up:
	$(PODMAN) compose up -d --build

local-status:
	$(PODMAN) compose ps

local-logs:
	$(PODMAN) compose logs -f

local-down:
	$(PODMAN) compose down

test:
	$(GO) test ./...

vps-build:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH="$(VPS_GOARCH)" $(GO) build -trimpath -o "$(VPS_BINARY)" ./cmd/macunaima

vps-provision:
	@$(RUN_ANSIBLE) -i "$(VPS_INVENTORY)" deploy/vps.yml $(ANSIBLE_ARGS)

vps-deploy: vps-build
	@$(RUN_ANSIBLE) -i "$(VPS_INVENTORY)" deploy/vps.yml $(ANSIBLE_ARGS) -e 'macunaima_binary="$(VPS_BINARY)"'
	bash deploy/check-public.sh

vps-check:
	bash deploy/check-public.sh
