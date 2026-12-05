# Macunaíma

Macunaíma é um bot anti-spam para grupos do Telegram. A versão em Go usa Go 1.25 e tem como objetivo usar o Google Gemini para detectar spam em mensagens e links. Consulte o `README.md` para o escopo e a configuração do projeto.

## Desenvolvimento

- Formate os arquivos Go alterados com `gofmt` e rode `go test ./...` quando houver código Go no módulo.
- Preserve a isenção de administradores na moderação e mantenha as configurações e os registros separados por grupo.
- Mantenha o token do Telegram e a chave do Gemini fora do código, dos logs e do controle de versão.
