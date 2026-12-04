# Macunaíma — Bot Anti-Spam para Telegram

![Macunaíma](./assets/macunaima.jpg)

Macunaíma é um projeto de bot de moderação para grupos do Telegram. O objetivo é usar o Google Gemini para detectar spam em mensagens e links e remover automaticamente o conteúdo identificado.

O branch `main` contém a base do módulo Go. A implementação original em TypeScript está no branch `ts`.

## Escopo da versão em Go

- Detectar e remover mensagens de spam, com isenção para administradores do grupo.
- Registrar avisos por usuário e aplicar a punição configurada quando o limite for atingido.
- Verificar novos membros com um captcha de boas-vindas.
- Permitir configurações e registros de moderação por grupo.

## Preparar o ambiente

- Instale o [Go](https://go.dev/dl/) 1.25 ou mais recente.
- No Telegram, fale com [@BotFather](https://t.me/BotFather), use `/newbot` e guarde o token do bot.
- Gere uma chave de API no [Google AI Studio](https://aistudio.google.com/apikey).
- Ao adicionar o bot ao grupo, promova-o a administrador com permissões para apagar mensagens e restringir membros.

Guarde o token do Telegram e a chave do Google Gemini fora do controle de versão.
