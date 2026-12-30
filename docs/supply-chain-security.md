# Seguridad de la cadena de suministro

Esta página describe los controles de CI de F1.12 ([plan](plan-security-wiring-apis.md), gate G14) en este
repositorio, cómo operarlos y qué no cubren. El flujo está en `.github/workflows/supply-chain.yml`.

**Estado: 🟡 Construido.** Cada herramienta se ejecutó en local y los scripts de decisión tienen pruebas. El workflow
todavía no se ha ejecutado en GitHub Actions. Hasta la primera ejecución verde allí, no es 🟢.

## Controles

| Control | Qué hace | Bloquea | Dónde |
|---|---|---|---|
| Acciones fijadas por SHA | Toda `uses:` externa lleva el SHA de 40 caracteres y la versión en un comentario | Revisión | `ci.yml`, `integration-nightly.yml`, `supply-chain.yml` |
| `govulncheck` | Analiza cada módulo Go. Cuenta solo vulnerabilidades cuyo código se llama (incluida la biblioteca estándar) | Sí | job `govulncheck`, `scripts/govulncheck-all.sh` |
| `npm audit` | Avisos `high` y `critical` del lockfile del dashboard | Sí | job `npm-audit` |
| Escaneo de secretos | gitleaks sobre todo el historial y sobre el árbol de trabajo | Sí | job `secrets`, `.gitleaks.toml` |
| Licencias | `go-licenses` por módulo y una revisión del lockfile de npm contra una lista permitida | Sí | job `licenses`, `.github/license-allowlist.txt` |
| DCO | Cada commit de un PR lleva `Signed-off-by` que coincide con el autor o el committer. Sin app de GitHub | Sí (solo en PR) | job `dco`, `scripts/check-dco.sh` |
| SBOM | CycloneDX JSON con `syft`, como artefacto del run y adjunto a cada release publicada | No aplica | job `sbom`, `sbom-release` |
| Excepciones con caducidad | Un hallazgo solo se tolera con una entrada que nombra el id, el motivo, el dueño y una fecha | Sí | `.github/security-exceptions.yml`, `scripts/vuln_gate.py` |
| Dependabot | Propone actualizaciones de acciones, de cada `go.mod` y de `dashboard/` cada semana | No | `.github/dependabot.yml` |

El workflow corre en cada PR hacia `main`, en cada push a `main`, cada lunes 05:41 UTC (para ver avisos nuevos sin
cambios de código), al publicar una release y a mano (`workflow_dispatch`). No usa `pull_request_target`. Todos los
jobs piden solo `contents: read`. La única excepción es `sbom-release`, que pide `contents: write` para subir un
archivo a la release.

## Herramientas y versiones

Las versiones y los checksums están al inicio de `supply-chain.yml` (`env:`). Cambiar una versión exige cambiar su
checksum en el mismo PR.

| Herramienta | Versión | Cómo se obtiene |
|---|---|---|
| Go (toolchain del job) | 1.26.12 | `actions/setup-go`, versión exacta que corrige GO-2026-7049, 7051 y 7052; se sube con cada aviso de la biblioteca estándar. Un toolchain viejo marca falsos hallazgos de la biblioteca estándar |
| `govulncheck` | v1.10.0 | `go install` (verificado por `sum.golang.org`) |
| `go-licenses` | v1.6.0 | `go install` |
| gitleaks | 8.30.1 | Binario de la release de GitHub, `sha256` fijado, `scripts/install-verified.sh` |
| syft | 1.57.2 | Igual que gitleaks |
| Node | 22 | `actions/setup-node` |
| kind, kubectl, helm, cert-manager (workflow `e2e-kind.yml`) | kind v0.33.0, kubectl v1.35.12, helm v3.17.3, cert-manager v1.22.0 | Versión y `sha256` en `tests/e2e/kind/versions.env`, con la fuente de cada hash. Los binarios sueltos y el manifiesto de cert-manager se bajan con `tests/e2e/kind/fetch-verified.sh`; el tar.gz de helm con `scripts/install-verified.sh`. Solo `linux/amd64`. Imagen del nodo `kindest/node:v1.35.8` fijada por digest. `actions/upload-artifact` v4.6.2 fijada por SHA |

Nunca se usa `curl | sh`. `install-verified.sh` descarga, compara el SHA-256 y solo entonces instala.

`tests/e2e/kind/fetch-verified.sh` hace lo mismo para archivos que no son tar.gz (binarios sueltos y el manifiesto de cert-manager): descarga, compara el SHA-256 y solo entonces deja el archivo en su sitio. Si el hash no coincide, borra la descarga y falla. Su prueba, `scripts/tests/test-fetch-verified.sh`, corre en el job de scripts auxiliares de `supply-chain.yml`.

**Excepción conocida del hash de cert-manager y de shellcheck:** cert-manager v1.22.0 no publica un archivo de checksums, solo el digest que GitHub muestra para el asset. El hash de `versions.env` es ese digest y coincide con el `sha256sum` de la descarga. Es una fuente más débil que un archivo firmado o publicado por el proyecto. shellcheck (herramienta de desarrollo local, no de CI) tampoco publica checksums. El workflow `e2e-kind.yml` se ejecutó en Actions con estas versiones y hashes ([run 52680738155](https://github.com/mercadoalex/titanops/actions/runs/52680738155), [run 52685492699](https://github.com/mercadoalex/titanops/actions/runs/52685492699), 2026-12-30) y las descargas verificadas funcionaron. Eso no valida la fuente del hash de cert-manager, que sigue siendo la más débil.

## Cómo actualizar los SHA de las acciones

1. Resuelve la etiqueta sin pasar por la API: `git ls-remote https://github.com/OWNER/ACCION refs/tags/vX.Y.Z "refs/tags/vX.Y.Z^{}"`.
2. Si hay una línea con `^{}` (etiqueta anotada), usa ese SHA. Si no, usa el único que aparece.
3. Escribe `uses: OWNER/ACCION@<sha40> # vX.Y.Z`.
4. Normalmente lo hace Dependabot. Revisa su PR como cualquier otro.

Comprobación rápida: `grep -rn 'uses:' .github/workflows | grep -vE '@[0-9a-f]{40}( |$)'` no debe devolver nada.

## Excepciones

`.github/security-exceptions.yml` es la única forma de tolerar un hallazgo. Reglas, aplicadas por `scripts/vuln_gate.py`:

- Una entrada por id de hallazgo y herramienta. No hay comodines ni ignorar todo.
- Campos obligatorios: `id`, `tool`, `reason`, `owner`, `expires`. Un campo desconocido o mal escrito es un error.
- `expires` es `AAAA-MM-DD` y no puede estar a más de 90 días.
- Una excepción vencida **hace fallar el job** aunque el hallazgo ya no exista. Se arregla el hallazgo o se renueva con un motivo nuevo en un PR.
- Una excepción que ya no coincide con ningún hallazgo genera una advertencia: bórrala.
- El escaneo sigue imprimiendo cada hallazgo tolerado, con dueño y fecha. Nada se oculta.

### Excepciones vigentes (2026-12-09, caducan 2027-01-31; GHSA-p4f5-76q4-ffq7 caduca 2027-03-22)

| Id | Herramienta | Qué es | Por qué no se arregla ya |
|---|---|---|---|
| GHSA-587h-7wmj-h5pm | npm-audit | `launch-editor` vía `vite` 5.4.21, solo en el servidor de desarrollo, en Windows | Requiere vite >= 6.4.4 (cambio mayor de la herramienta de build) |
| GHSA-p4f5-76q4-ffq7 | npm-audit | `vite` 5.4.21 (crítico): el servidor de desarrollo expuesto a la red permite ejecución remota de código. Solo aplica mientras corre `vite`; el bundle de producción (`dist/`) no contiene vite | Requiere vite >= 6.4.6 (cambio mayor, hay un PR abierto de Dependabot). Mitigación: `dashboard/vite.config.ts` fija `server.host` y `preview.host` en `127.0.0.1` con `strictPort`, así que el servidor no queda expuesto a la red por defecto. Caduca 2027-03-22 |

Se corrigió sin excepción: `npm audit fix` en `dashboard/package-lock.json` resolvió seis de los siete avisos `high`
(`nanoid`, `source-map-js`, `browserslist`, `postcss`, entre otros) sin cambiar `package.json`. Quedan avisos
`moderate` de `vite` y `esbuild` que no se bloquean (el umbral es `high`).

## Lista de licencias

`.github/license-allowlist.txt` refleja las clases "Permitida" y "Permitida con cuidado" de
[third-party-code-policy](third-party-code-policy.md). Lo que no está en la lista falla: GPL, AGPL, SSPL, BUSL,
Commons Clause, licencias no comerciales y "sin licencia". Para aceptar otra licencia se edita ese archivo en un PR
que también actualice la política. `CC-BY-4.0` está permitida por `caniuse-lite`, un paquete de datos usado solo en la
construcción del dashboard. `BlueOak-1.0.0` (permisiva, comparable a MIT) está permitida por `lru-cache`, que `jsdom` trae
al arnés de pruebas del dashboard.

Los módulos propios (`github.com/mercadoalex/...`) se omiten porque la licencia está en la raíz del repositorio.

## Secretos

El historial completo (76 commits) y el árbol dieron dos hallazgos: el vector de prueba público de Standard Webhooks
en `shared/titanops-export/signing_test.go`. Se permite con una regla que exige **archivo y valor exactos**
(`.gitleaks.toml`), así que un secreto real en el mismo archivo se sigue detectando. Se comprobó sembrando una clave
falsa: gitleaks la reporta.

## SBOM

- Formato: CycloneDX 1.7 JSON, generado por `syft scan dir:.`.
- Dónde: artefacto `sbom-cyclonedx` de cada run (90 días) y `sbom.cdx.json` adjunto a cada release publicada.
- Alcance: módulos Go (`go.mod`) y dependencias de **producción** de npm. Las de desarrollo del dashboard no entran.
- Es un inventario. No está firmado ni atestiguado (ver abajo).

## DCO

`scripts/check-dco.sh BASE HEAD` revisa cada commit que no sea de merge. Falla si no hay un trailer
`Signed-off-by: Nombre <correo>` cuyo correo coincida con el del autor o el del committer. Se omiten los commits cuyo autor
coincide con `DCO_EXEMPT_AUTHORS` **y** cuyo committer coincide con `DCO_EXEMPT_COMMITTERS`. Por defecto son los correos
exactos de dependabot y renovate (`NNN+dependabot[bot]@users.noreply.github.com`) con `noreply@github.com` como
committer, que es como GitHub registra esos commits. Un correo inventado como `evil[bot]@users.noreply.github.com` ya
no se exime (hay una prueba). El correo del autor y del committer es texto libre en git: quien falsifique ambos
exactamente sigue saltándose la comprobación, así que la revisión y la protección de rama siguen siendo el control. Para
arreglar un PR: `git rebase --signoff origin/main` y `git push --force-with-lease`. Al firmar, el contribuidor
declara el [Developer Certificate of Origin](https://developercertificate.org/). El texto para `CONTRIBUTING.md`
sigue pendiente.

## Pruebas locales hechas

Todas el 2026-12-09, en un sandbox, sobre la rama `ci/supply-chain-hardening`.

| Comprobación | Resultado |
|---|---|
| `scripts/tests/test_scripts.py` (21 pruebas), `scripts/tests/test-check-dco.sh` (12 casos) y `scripts/tests/test-install-verified.sh` (7 casos) | Pasan |
| `govulncheck` v1.10.0 con Go 1.26.12 sobre los 15 módulos | 5 hallazgos alcanzables, todos con excepción. Con las excepciones vacías el gate sale con código 1 |
| `npm audit` sobre el lockfile corregido | 1 `high` (vite), con excepción. 7 antes de la corrección |
| `go-licenses` con la lista permitida, 15 módulos | Pasa |
| Licencias npm (114 paquetes) | Pasa. Con GPL sembrada en una prueba unitaria, falla |
| gitleaks 8.30.1, historial y árbol | Sin hallazgos con `.gitleaks.toml`. Una clave sembrada se detecta |
| `syft` 1.57.2 | SBOM de 179 componentes |
| Excepción vencida (fecha simulada 2027-02-02) | El gate sale con código 1 |
| Commit sin `Signed-off-by` | `check-dco.sh` sale con código 1 |
| `actionlint` sobre los tres workflows | Sin errores |
| `go build`, `go vet`, `go test` y `scripts/check-chart-rbac.sh` | Pasan |

## Qué no cubre

- **No se ha ejecutado en GitHub Actions.** Los permisos, la caché y la instalación de herramientas en el runner no están verificados.
- **Firma de imágenes y atestación del SBOM (G14): ⚪ Planeado.** No se publican imágenes todavía. Cuando existan, firmar con cosign (sin llave, OIDC) y adjuntar el SBOM como atestación.
- **`cargo audit` y `cargo deny`:** este repositorio no tiene Rust. `vuln_gate.py` ya acepta la salida JSON de `cargo audit`; los repositorios de Rust lo conectan.
- **Los otros repositorios** (earthworm, tlapix, ebeecontrol, quack, OllinAI-, db-sensor-operator) reciben su propio PR.
- **Vulnerabilidades en código que no se llama** no bloquean en `govulncheck` (decisión de la herramienta). Aparecen como informativas en su salida de texto, no en este gate.
- **Las releases no dependen del escaneo.** Una release o tag creada con `main` en rojo se publica igual. La única barrera es la protección de rama (checks obligatorios), que es un ajuste del repositorio.
- **Las excepciones se indexan por id de hallazgo y herramienta**, no por paquete. Una excepción escrita para una dependencia de desarrollo cubre también el mismo id si aparece en una de producción. Nombra el paquete en `reason` y revisa las entradas cuando cambien las dependencias.
- **Hacer obligatorios los checks** requiere activar protección de rama en GitHub. Eso no se puede hacer desde el repositorio.
- **Imágenes de contenedor y chart de Helm:** no hay escaneo de imágenes ni de manifiestos más allá de `check-chart-rbac.sh`.

## Archivos reutilizables en otros repositorios

Copiar tal cual (no mencionan titanops salvo el prefijo de módulo propio, ajustable con `OWN_MODULE_PREFIX`):

- `scripts/vuln_gate.py`, `scripts/install-verified.sh`, `scripts/check-dco.sh`, `scripts/check-npm-licenses.py`
- `scripts/go-modules.sh`, `scripts/govulncheck-all.sh`, `scripts/go-licenses-all.sh`
- `scripts/tests/test_scripts.py`, `scripts/tests/test-check-dco.sh`, `scripts/tests/test-install-verified.sh`
- `.github/license-allowlist.txt`, `.github/security-exceptions.yml` (vaciar las entradas y dejar `exceptions: []`)
- `.gitleaks.toml` (quitar la regla del vector de prueba)
- `.github/workflows/supply-chain.yml` como estructura: quitar los jobs que no apliquen y ajustar la ruta del lockfile de npm

`.github/dependabot.yml` se genera por repositorio, un bloque `gomod` por cada `go.mod`.
