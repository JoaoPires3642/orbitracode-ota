# orbitracode-ota

Servidor de atualização do OrbitraCode Desktop (Tauri 2). Sobe na VM3 pelo Dokploy, no mesmo projeto do painel e do runner.

O desktop consulta:

- `GET /latest.json` — manifesto completo. O APK Android lê este arquivo na abertura e, se a versão for maior, oferece o pacote `android-aarch64` (ou `android-universal`).
- `GET /{target}/{arch}/{current_version}` — `204` quando não há pacote mais novo para aquela plataforma, ou o manifesto quando há
- `GET /releases/<arquivo>` — o pacote (`.tar.gz`, AppImage, etc.)
- `GET /health`

## Canal frontend (live update sem APK)

Além do APK inteiro, o manifesto carrega o canal `frontend`: um zip só com o bundle web (`dist/`). O app baixa e aplica sozinho — APK novo só é preciso quando muda Rust/nativo, permissões ou assinatura.

```json
{
  "version": "0.1.17",
  "platforms": { "android-aarch64": { "signature": "", "url": ".../OrbitraCode-0.1.17.apk" } },
  "frontend": {
    "version": "0.1.17+f124",
    "app_version": "0.1.17",
    "url": "https://orbitracode-ota.83.149.90.200.sslip.io/releases/frontend/OrbitraCode-frontend-0.1.17+f124.zip",
    "sha256": "<sha256 do zip>",
    "notes": "O que mudou no front."
  }
}
```

Regra do app: aplica se `frontend.version` for diferente da instalada **e** `frontend.app_version` for igual à versão do app. Sem `url`, sem update.

Os arquivos ficam no volume montado em `/data` (`latest.json` e `releases/`). Na primeira subida, se o volume estiver vazio, o servidor copia o manifesto inicial (versão `0.1.14`, sem plataformas).

## Publicar uma versão

1. Gere o build do desktop com a assinatura do updater do Tauri. A chave privada não entra neste repositório.
2. Coloque o pacote em `/data/releases/` no volume `orbitracode-ota`.
3. Atualize `/data/latest.json`. A chave da plataforma é `alvo-arquitetura`, por exemplo `linux-x86_64`.

```json
{
  "version": "0.1.16",
  "notes": "O que mudou.",
  "pub_date": "2026-11-26T23:00:00-03:00",
  "platforms": {
    "linux-x86_64": {
      "signature": "conteúdo do arquivo .sig",
      "url": "https://orbitracode-ota.83.149.90.200.sslip.io/releases/OrbitraCode_0.1.15_amd64.AppImage.tar.gz"
    },
    "android-aarch64": {
      "signature": "",
      "url": "https://orbitracode-ota.83.149.90.200.sslip.io/releases/OrbitraCode-0.1.16.apk"
    }
  }
}
```

Versão igual ou menor que a instalada não dispara download. Plataforma sem `url` responde `204`.

## Local

```bash
go test ./...
OTA_DIR=./data OTA_SEED=./seed/latest.json go run ./cmd/ota
```
