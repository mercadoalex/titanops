# Revisión de arquitectura: cabos sueltos, acoplamiento, APIs y seguridad

Fecha: 2026-12-08. Está en español. Estado: **análisis para decidir**, sin cambios de código.

## Cómo se hizo y qué no cubre

Tres lecturas de código en paralelo (plataforma titanops, OllinAI, y los demás repos) más verificaciones propias
con `grep` de las afirmaciones más graves. Cada hallazgo cita archivo y línea cuando los tengo.

No cubre: el interior de los módulos de titanops (`modules/*`), los backends de exportación más allá de lo ya
revisado, `shared/titanops-ai` a fondo, ni Falco, Sysdig o herramientas externas. Las rutas de OllinAI que no
abrí completas (la mayoría salvo webhooks, gates y colector) se evaluaron con `grep`. Esos puntos están marcados
**sin verificar**. Nada de esto se ejecutó en un clúster.

Estado de las ramas al revisar: los arreglos de seguridad de ebeecontrol, tlapix, db-sensor-operator y la
autenticación del gateway **ya están fusionados**. OllinAI #7 **no** lo está, así que lo que digo de OllinAI
describe `main`.

---

## 1. Resumen

**La arquitectura de titanops hoy es una intención, no un sistema conectado.** Las piezas existen y varias están
bien hechas, pero el flujo central no está cableado y el despliegue describe otra cosa que el código.

| # | Hallazgo | Evidencia |
|---|---|---|
| 1 | **El motor de correlación nunca recibe eventos.** `engine` se crea y termina descartado (`_ = engine`). Nadie llama a `Ingest` fuera del runner de evaluación | `cmd/titanops/main.go` (final), `grep "\.Ingest("` |
| 2 | **El gateway y el dashboard muestran datos vacíos o inventados.** Ningún código no-test llena los stores. `/api/health` devuelve cuatro módulos "operational" fijos | `gateway/stores.go:15-26`, `gateway/*.go` |
| 3 | **"Aprobar" y "pausar" no hacen nada.** `ApproveAction` solo escribe un resultado "success" en memoria. `IsModulePaused` no lo consulta nadie | `gateway/overrides.go` |
| 4 | **El chart describe microservicios, el código es un solo binario.** El chart despliega gateway, correlación (gRPC :50051) y NATS por separado. El código no tiene servidor gRPC, ni cliente NATS, ni binario de correlación | `helm/titanops/templates/*`, `go.mod` |
| 5 | **El chart no arrancaría bien:** la sonda de readiness pide `/readyz`, que no existe (`main.go` solo registra `/healthz`) | `gateway-deployment.yaml:60`, `main.go` |
| 6 | **Los backends de exportación del binario son stubs que descartan todo.** Los reales (los de PR #18) existen pero `main.go` no los usa | `main.go` (`prometheusBackend`, etc.) |
| 7 | **El permiso del umbrella deshace los arreglos de menor privilegio.** Un solo ClusterRole compartido da lectura de Secrets en todo el clúster, `nodes patch`, `pods delete`, NetworkPolicies y Deployments, a la identidad del gateway y de la correlación | `helm/titanops/templates/shared-rbac.yaml` |
| 8 | **Hay cuatro definiciones distintas de "evento".** Proto, struct Go, tipos de correlación, tipos del gateway, más los del dashboard copiados a mano. No hay código generado del proto | ver sección 4 |
| 9 | **OllinAI en `main` tiene fallas críticas** (colector sin autenticación real, secretos en texto plano). El arreglo está en PR #7 sin fusionar | sección 7 |
| 10 | **El estado de plataforma no sobrevive a un reinicio ni a más de una réplica.** Todo está en memoria, incluida la auditoría | sección 6 |

Esto cambia una cosa de lo que dije en el pitch: en la tabla de estado puse la correlación y el gateway como 🟡
Construido. Es cierto para las bibliotecas. **El flujo de punta a punta entre ellas es ⚪ Planeado**, y la
documentación de estado ya lo decía en parte. Conviene reforzarlo.

---

## 2. Decisiones de arquitectura que siguen sin tomarse

Cada una tiene una propuesta. Las que necesito de ti están en la sección 9.

| # | Indefinición | Propuesta | Por qué importa ahora |
|---|---|---|---|
| D1 | **Topología:** monolito modular, microservicios o agentes | Monolito modular en el clúster + agentes por nodo + SaaS aparte. Separar procesos **solo por privilegio** (sección 5) | El chart y el código ya discrepan |
| D2 | **Contrato de eventos** (una fuente de verdad) | Proto como fuente, código generado en Go y TypeScript, sobre CloudEvents (ADR 0001). Un solo mapa de severidad | Hoy hay 4 definiciones y se desvían |
| D3 | **Persistencia** | PostgreSQL para incidentes, aprobaciones y auditoría (ADR 0003). Auditoría con cadena de hashes | Nada sobrevive a un reinicio |
| D4 | **Cómo se ejecuta una acción** | Máquina de estados propuesta → aprobada → ejecutada/omitida/fallida/revertida, con idempotencia y un ejecutor por clase de acción | No hay L3 (aprobación real) ni reversa |
| D5 | **Identidad y autorización entre componentes** | Humanos: OIDC. Cargas: identidad de ServiceAccount con mTLS (la malla o Cilium). Eventos firmados. Permisos por clase de acción | Hoy NATS, gRPC e ingesta no tienen autenticación |
| D6 | **Multi-tenencia del SaaS** | Regla única: el tenant sale **de la identidad autenticada**, nunca de la petición | OllinAI la viola en varias rutas |
| D7 | **Estándar de API** | `/v1`, errores `application/problem+json`, paginación por cursor, `Idempotency-Key`, límites, OpenAPI como fuente | Hoy cada API hace lo suyo |
| D8 | **Contrato de módulo** | Un módulo es "eventos de entrada y salida + salud + configuración". Puede correr en proceso o como agente | `platform.Module` solo sirve en proceso |
| D9 | **Versionado y repos** | Etiquetar módulos compartidos (lo dice `VERSIONING.md`) y que los repos externos los consuman por versión, no por copia | Hoy `go.mod` usa `v0.0.0` con `replace`, no compila fuera del workspace |
| D10 | **Duplicados TS/Go** (ebeecontrol, earthworm) | Un solo código canónico por módulo | Dos bases que derivan |
| D11 | **Modelo de amenazas** | Un STRIDE por frontera de confianza. **No existe ninguno** | Sin él, los arreglos son reactivos |
| D12 | **Privacidad y datos que salen del clúster** | Lista de campos que viajan, qué se redacta, retención | Etiquetas, nombres de pod y payloads pueden ser sensibles |
| D13 | **Licencias y gobierno** | Elegir licencia. Faltan `LICENSE` en titanops, tlapix y earthworm. La AGPL de Koney condiciona cómo integramos | Bloquea el lanzamiento |
| D14 | **Observabilidad de nuestros propios componentes** | `slog` estructurado, OTel, `/metrics`, `/readyz`, nombres estándar | Casi ninguno la tiene |
| D15 | **Política de compatibilidad** (CRDs, API, eventos) | Semver, ventana de deprecación, pruebas de contrato | Cualquier cambio rompe consumidores |
| D16 | **Configuración** | Un modelo tipado y validado, secretos por referencia | Hay tres estilos conviviendo |
| D17 | **Cadena de suministro** | Acciones fijadas por SHA, SBOM, firma de imágenes, escaneo | Solo el operador pinea acciones |

---

## 3. Arquitectura hexagonal: dónde sí, dónde no

**Respuesta corta:** sí, pero **solo en el núcleo de dominio**. En el resto sería sobreingeniería.

### Qué ya está bien

| Pieza | Por qué |
|---|---|
| `correlation.ActionExecutor` | Puerto definido por el consumidor, inyectado en `NewEngine`, con adaptadores de prueba (`NoOp`, `Failing`, `Recording`). Es el modelo a copiar |
| Autenticación del gateway | `AuthenticatorFromEnv(getenv, readFile)` recibe sus dependencias. Se prueba sin E/S |
| `export.Fetcher`, `validateDestination` | La política se aplica antes de la E/S |
| `modules/ollinai` | `ports.go` oculta HTTP detrás de una interfaz. Es el mejor ejemplo de puertos y adaptadores del portafolio |
| `ai_backend` de tlapix | Puerto con dos implementaciones |
| Operador | El sink (`composite`, Datadog, webhook) es un puerto con adaptadores |

### Qué está mal

| Problema | Evidencia |
|---|---|
| **Interfaces definidas por el proveedor, no por el consumidor.** `export.Backend` y `Exporter` viven en el mismo módulo que todos sus adaptadores | `titanops-export` |
| **Sin puertos de persistencia.** El gateway expone structs concretos (`Gateway.Actions()`...) | `gateway/gateway.go:60-87` |
| **El dominio mezclado con E/S y reloj.** `time.Now()` directo en motor, gateway y stores | `correlation/engine.go:163,178,209,421`, `gateway/handler.go:70`, `gateway/audit.go:42` |
| **Un ID de incidente que puede colisionar:** `inc-<UnixNano>` | `engine.go:163` |
| **`platform` expone el DTO del adaptador.** El puerto `Kernel` usa `export.Event` | `kernel.go:70,288` |
| **OllinAI no tiene dominio separado de DynamoDB.** Unos 45 archivos importan el SDK de AWS. Las claves `TENANT#...` están en rutas, Lambdas y dashboards | `src/lib/types/dynamo.ts`, `webhooks/deployments/route.ts:90-91,126-127` |
| **ebeecontrol TypeScript** no tiene capa de puertos formal. Las costuras son objetos de opciones | `src/koney/*`, `src/agent/*` |

### Regla práctica propuesta

1. **Núcleo hexagonal:** correlación, política y guardas, cola de aprobación, motor de decisión. Dominio puro (sin `time.Now`, sin HTTP, sin K8s), con puertos: `Clock`, `IDGenerator`, `EventSource`, `ActionExecutor`, `Store`, `Notifier`, `Enricher`.
2. **Los puertos los define quien los consume**, en su propio paquete, y los adaptadores los implementan.
3. **Adaptadores finos:** módulos, exportadores, API HTTP, Kubernetes.
4. **No aplicarlo al CRUD.** En OllinAI basta una capa de repositorio delgada por agregado (integración, equipo, servicio) y la regla D6. No hace falta un hexágono completo ahí.
5. **Sin DTO de adaptador en el dominio:** el evento del dominio no puede ser el struct de la librería de exportación.

---

## 4. Acoplamiento

### El centro de gravedad es un struct de una biblioteca de E/S

`export.Event` lo importan correlación, contexto, plataforma, earthworm, ebeecontrol, ollinai, eval y `cmd`. La misma
biblioteca contiene transporte, firma, política de red y backends. Cambiar el transporte puede arrastrar a todos.

**Propuesta:** extraer un módulo `titanops-events` (solo tipos del dominio y el esquema, sin E/S) que importen todos,
y que `titanops-export` sea un adaptador más.

### Duplicación a resolver

| Qué | Dónde | Problema |
|---|---|---|
| Enfriamiento y límite por hora | TS `response-guard.ts:39-50,114-120`, Go `modules/earthworm/guard.go:37,55-72`, Go `quack/engine/safety.go:13-52` | Tres implementaciones con claves y valores distintos |
| ebeecontrol | TS `src/koney/*`, `src/agent/*` y Go `modules/ebeecontrol/*` | Puertos casi 1:1, dos bases |
| earthworm | `src/agent`, `src/server` y `modules/earthworm/*` | Igual |
| DORA | `metrics/dora/route.ts` (266 líneas), `lambdas/dora-computer/handler.ts` (459), `lib/metrics/computers/*` | Tres sitios |
| Puntaje de riesgo | `risk-scorer/handler.ts` (685), `lib/metrics/computers/risk.ts`, `lib/metrics/utils/risk-score.ts`, `risk/assess/route.ts` | Tres a cuatro |
| Infraestructura de OllinAI | `infra/*.ts` y `infra/terraform/*.tf` | Dos fuentes de verdad |
| Severidad | tlapix 0-3, proto 0-5, `export.Event` cadena, operador cadena libre | Mapeos con pérdida |
| Configuración | `titanops-config`, lectores de entorno en quack, TS y el operador | Tres estilos |
| Escenarios de evaluación | `earthworm/eval/runner` y `titanops/eval/runner` | Copias |

### Divergencias del esquema de eventos

- **Proto contra Go:** el proto usa enums para `Severity` y `Module`, el struct usa cadenas. El proto no tiene módulo OllinAI aunque existe `modules/ollinai`. No hay código generado ni conversor.
- **`confidence`:** `double` 0-100 en el proto, `int` en correlación y gateway, `float64` en `AutonomousAction`.
- **ID de incidente:** el proto dice UUID v4, el código genera `inc-<UnixNano>`.
- **Gateway:** define sus propios `CorrelatedIncident` y `AutonomousAction` sin importar los del motor, y **no hay un conversor** entre ambos. Es desacoplamiento limpio, pero nada los conecta.
- **Dashboard:** tipos copiados a mano del gateway, sin validación en tiempo de ejecución.

### Otros acoplamientos

- `go.mod` declara dependencias que no se importan (`ebeecontrol` declara ai, config y k8s sin usarlas).
- `Kernel.K8sClient()` devuelve `nil` porque `main.go` nunca llama `SetK8sClient`. Si earthworm o ebeecontrol no lo manejan, fallan.
- Contrato roto con OllinAI: titanops llama a `/api/v1/deployments/risk` y `/api/v1/metrics/dora` con un token Bearer. Esas rutas no existen en OllinAI. La autenticación de `v1` es por sesión de NextAuth. Además, titanops espera webhooks de OllinAI y OllinAI no envía ninguno.

---

## 5. ¿Microservicios?

**No.** Y conviene decirlo ahora, porque el chart ya sugiere lo contrario.

**Por qué no:** el equipo es pequeño, el flujo central ni siquiera está cableado, y cada servicio nuevo agrega red,
autenticación, versionado y despliegue. Tampoco hay evidencia de que algún componente necesite escalar por separado.

**Cuándo sí separar un proceso (criterios):**
1. **Por privilegio.** Lo privilegiado y cercano al kernel no debe vivir junto a lo que escribe en la API de Kubernetes.
2. **Por dominio de fallo.** Algo cuya caída no debe afectar al resto.
3. **Por escala o ciclo de vida** demostrados con datos.

### Topología objetivo propuesta

El principio es **separar el privilegio de observar del privilegio de actuar.**

```mermaid
flowchart LR
  subgraph NODE["Por nodo: privilegio de kernel, sin escritura en la API de K8s"]
    direction TB
    TET["Tetragon"]
    AQ["Agente Quack"]
    AE["Agente Earthworm"]
    AT["Agente Tlapix"]
  end

  subgraph CORE["titanops-core: un Deployment, alta disponibilidad, sin privilegios de nodo"]
    direction TB
    ING["Ingesta de eventos<br/>autenticada (mTLS)"]
    COR["Correlación"]
    POL["Política y guardas"]
    APR["Cola de aprobación"]
    API["API v1 + dashboard"]
    DB[("PostgreSQL<br/>incidentes, aprobaciones, auditoría")]
    ING --> COR --> POL --> APR
    COR --> API
    APR --> API
    POL --> DB
    APR --> DB
  end

  subgraph ACT["Actuadores: un ServiceAccount por clase de acción"]
    direction TB
    A1["aislar pod<br/>NetworkPolicy solo en namespaces objetivo"]
    A2["cordon<br/>patch de nodos"]
    A3["rotar o renovar certificados"]
  end

  NODE -->|"eventos firmados"| ING
  APR -->|"solicitud de acción firmada"| ACT
  ACT -->|"resultado y reversa"| DB
  CORE -->|"CloudEvents firmados"| EXT["Herramientas del cliente"]
```

- Los **agentes de nodo** son privilegiados pero no pueden cambiar objetos de Kubernetes.
- El **núcleo** correlaciona, decide y pide aprobación. No tiene ningún permiso de escritura sobre la carga del cliente.
- Cada **actuador** tiene solo los verbos de su clase de acción y valida la guarda otra vez antes de ejecutar (defensa en profundidad).
- La **SaaS** es otro sistema (ADR 0003) que recibe lo que el cliente decida enviar.

Esto reemplaza el ClusterRole compartido de hoy. Un compromiso del gateway ya no sería un compromiso de `nodes patch`.

---

## 6. Estado, concurrencia y robustez de la plataforma

| Problema | Evidencia | Efecto |
|---|---|---|
| Todo el estado en memoria, sin límites | `gateway/stores.go`, `audit.go`, `overrides.go`, `engine.go:134` | Se pierde al reiniciar, crece sin tope, no sirve con más de una réplica |
| La auditoría está en memoria, sin integridad | `gateway/audit.go` | Se puede alterar y no sobrevive. Auditoría que no audita |
| `Get` y `UpdateOutcome` son dos bloqueos separados | `overrides.go` | Aprobar y rechazar a la vez compiten |
| Setters del kernel sin candado, lectores sin candado | `kernel.go:84,89,333,343` | Carrera de datos |
| `Emit` lanza una goroutine por suscriptor y evento, sin `recover` ni límite | `kernel.go:299-306` | Un pánico en un manejador tumba el proceso. Crecimiento sin tope |
| Las suscripciones nunca se liberan | `kernel.go` (`Subscribe`/`Close`) | Fuga |
| Aislamiento de pánico solo en Start, Stop y HealthCheck | `kernel.go:142-283` | Una goroutine propia de un módulo sí tumba todo |
| Un módulo puede emitir con el campo `Module` de otro | `kernel.go:288` | Suplantación entre módulos |
| Un módulo fallido no se reinicia | `kernel.go` | Sin recuperación |
| `limit` de las consultas sin máximo, `pausedModules` sin límite | `handler.go:34-46`, `overrides.go:151` | Un operador puede crecer memoria sin tope |
| Apagado: el servidor HTTP sigue aceptando mientras se detienen módulos, y el exportador nunca se vacía | `main.go` (final) | Pérdida de eventos al cerrar |
| `Fatalf` en el apagado omite los `defer` | `main.go` | |
| Los guardas de ebeecontrol, quack y earthworm guardan el estado en memoria | `response-guard.ts:94-120`, `safety.go` | Un reinicio los restablece: el límite por hora se evade reiniciando |

---

## 7. APIs

### Estado de la API del gateway

| Aspecto | Hoy | Estándar propuesto (D7) |
|---|---|---|
| Versión | Ninguna (`/api/...`) | `/v1/...` |
| Errores | Texto plano con `http.Error`. Éxitos en JSON | `application/problem+json` (RFC 9457) |
| Códigos | Todo error de `overrides` es 404. Parámetros inválidos se ignoran en silencio | 400 con detalle, 404 solo si no existe, 409 en conflictos de estado |
| Paginación | Ninguna, `limit` sin máximo | Cursor, máximo fijo |
| Idempotencia | Aprobar y rechazar se repiten sin comprobar el estado | `Idempotency-Key` y máquina de estados (D4) |
| Límites de tasa | Ninguno | Por identidad |
| Tamaño de cuerpo | Solo en `overrides` (16 KiB) | En todas las rutas con cuerpo |
| Validación | `action_id` y `module_id` sin formato | Esquema, `DisallowUnknownFields` |
| CORS | Ninguno (solo mismo origen) | Decisión explícita |
| TLS | Ninguno (HTTP plano) | TLS o malla. Tokens Bearer viajan en claro |
| Dos "salud" | `/api/health` (datos fijos) y `/api/modules/health` (reales) | Una sola, con `/readyz` y `/livez` sin autenticación y sin datos |
| Especificación | Ninguna | OpenAPI como fuente, clientes generados (reemplaza los tipos copiados del dashboard) |

El **proto** no define ningún servicio, solo mensajes. No hay API gRPC, aunque el chart configura `:50051`.

### OllinAI (en `main`)

- **Dos mecanismos reales de autenticación:** JWT de NextAuth y HMAC por integración. No hay API keys, así que la API `v1` solo la puede usar una sesión de navegador. Un cliente de máquina no puede.
- **Formato de error inconsistente:** `{error}`, `{error, fields}`, `{error, code}`, `{error, detail}`.
- **Versionado:** solo `v1` para exportación. Todo lo demás sin versión.
- **Límite de tasa:** solo en las 3 rutas `v1`, y es un `Map` en memoria. En funciones sin estado de Vercel no limita nada. Login, registro, restablecimiento, ambos webhooks y el colector no tienen límite.
- **Idempotencia del webhook de despliegues:** la comprobación y el `PutCommand` no son atómicos. Dos entregas simultáneas pueden insertarse. La clave de deduplicación usa solo el primer SHA y el primer servicio.
- **Sin límite de tamaño de cuerpo** antes de `await request.text()`.
- **CSRF:** las rutas JSON propias dependen de la cookie SameSite.
- Puntos **sin verificar:** si hay una rama de Vercel KV para el límite de tasa, y las rutas de integraciones, equipos y servicios (evaluadas por `grep`).

### Contratos entre componentes

| Enlace | Estado |
|---|---|
| titanops → OllinAI (`/api/v1/deployments/risk`, `/api/v1/metrics/dora`) | **Roto.** Las rutas no existen y la autenticación no encaja |
| OllinAI → titanops (webhooks firmados) | **Roto.** OllinAI no envía webhooks |
| Agente Rust → colector | No encontré dónde el agente fija un encabezado de autenticación. **Sin verificar** |
| Agente de nodo → núcleo | No existe canal definido |
| Gateway → correlación (gRPC) | El chart lo configura. El código no existe |

---

## 8. Seguridad: registro de hallazgos

Gravedad según el daño posible con las condiciones de hoy. "Estado" dice si ya está resuelto en `main`.

### Alta o crítica

| # | Hallazgo | Dónde | Estado |
|---|---|---|---|
| S1 | **Colector de OllinAI sin autenticación real.** El tenant se toma del prefijo del token. Cualquiera escribe telemetría para cualquier tenant | `src/lib/collector/auth.ts` | **Abierto en `main`.** Arreglado en PR #7 |
| S2 | **Secretos de webhook en texto plano** en la base de datos, sin protección contra repetición | `integrations/route.ts:148-158`, `hmac.ts` | Abierto. PR #7 cifra, añade marca de tiempo |
| S3 | **ClusterRole compartido de titanops** con Secrets de todo el clúster, `nodes patch`, `pods delete`, NetworkPolicies y Deployments | `shared-rbac.yaml` | **Abierto** |
| S4 | **Quack:** `privileged: true`, `hostPID`, `hostNetwork`, imágenes `:latest` con cuenta de ECR fija, sin `USER`, `/decisions` sin autenticación, y un probe `/health` que **no tiene manejador** (solo existe `/decisions`) | `quack/manifests/quack-service.yaml`, `api/server.go:34` | **Abierto.** Un probe de liveness que devuelve 404 hace que Kubernetes reinicie el contenedor |
| S5 | **Earthworm: ingesta y WebSocket sin autenticación**, `CheckOrigin` devuelve siempre `true`. Se pueden inyectar latidos y eventos que alimentan la remediación | `earthworm/src/server/main.go:220-232`, `ws.go:141` | **Abierto** |
| S6 | **Rutas de OllinAI sin alcance de tenant:** `gates/deploy` (el llamante fija sus propias puntuaciones y obtiene un veredicto "proceed"), `rules`, `bundles`, `predictions`, `settings/residency`. Hoy son stubs. Se vuelven un agujero entre tenants al conectarlas | `src/app/api/*` | Abierto, latente |
| S7 | **Terraform de OllinAI publica la llave secreta del usuario IAM** como salida (queda en el estado), y **un solo rol compartido por todas las Lambdas** con `Scan` en todas las tablas | `vercel_iam.tf:86-93`, `lambda.tf:38-58` | Abierto. Se resuelve con ADR 0003 (roles, OIDC) |

### Media

| # | Hallazgo | Dónde | Estado |
|---|---|---|---|
| S8 | Token de restablecimiento de contraseña **escrito en el log**, redirección abierta con `callbackUrl`, sin encabezados de seguridad, sin límite de tasa de inicio de sesión | `reset-password/route.ts:43-46`, `sign-in/page.tsx` | PR #7 arregla el log. El resto, abierto |
| S9 | Middleware con `startsWith` en rutas públicas y exención por `.` en el nombre | `src/middleware.ts:29-42,59,64` | Abierto |
| S10 | `tenant-scope` valida por prefijo sin delimitador (`abc` coincide con `abcd`) y casi nadie lo usa | `src/lib/dynamo/tenant-scope.ts:378-450` | Abierto |
| S11 | Tlapix: interfaz web y `/metrics` sin autenticación, con opción de Ingress | `web_ui.rs`, `prometheus.rs:127` | Abierto |
| S12 | Gateway de titanops: HTTP plano, tokens estáticos sin caducidad ni rotación, **sin registro de fallos de autenticación**, un rol de lectura ve toda la auditoría y las cadenas de razonamiento | `gateway/auth.go`, `main.go` | Parcial: autenticación fusionada en PR #16 |
| S13 | NATS y gRPC del umbrella sin autenticación | `helm/titanops/templates/event-bus-deployment.yaml` | Latente: el código aún no los usa |
| S14 | Auditoría en memoria, sin cadena de hashes ni firma | `gateway/audit.go` | Abierto |
| S15 | Un módulo puede emitir eventos suplantando a otro | `kernel.go:288` | Abierto |
| S16 | Valores del chart con secretos en texto plano (`authToken` de ollinai, `hecToken`, `apiToken`) | `helm/*/values.yaml` | Abierto |
| S17 | CI de OllinAI no bloquea: `lint ... || true`, `npm audit ... || true`. No se prueba Rust ni Terraform | `ci.yml`, `package.json` | Abierto |
| S18 | **Sin SBOM, sin firma de imágenes, sin escaneo** en ningún repo. Acciones de GitHub con etiquetas mutables salvo el operador y el flujo nocturno. Quack y earthworm sin CI | varios | Abierto |
| S19 | **Sin LICENSE** en titanops, tlapix y earthworm, aunque los README dicen MIT | raíces | Abierto |

### Baja o latente

| # | Hallazgo | Estado |
|---|---|---|
| S20 | `LocalProvider` arma una ruta con `ModuleID` sin sanear (`../`). Hoy el gateway no lo alcanza | Latente |
| S21 | `dryRunExecutor` y `prefixLogger` registran parámetros con `%v`, sin redacción | Abierto |
| S22 | Si se define `DYNAMODB_ENDPOINT` en producción, OllinAI usa credenciales falsas en silencio. `USE_DAX` no hace nada | Abierto |
| S23 | Imágenes base en etiquetas sin digest, `golang:1.21` (fuera de soporte) en earthworm | Abierto |

### Ya resuelto en `main`

ebeecontrol: aislamiento del pod correcto, modo seco por defecto, RBAC mínimo (PR #1). Tlapix: sin lectura de Secrets
en todo el clúster, permisos de llave ACME (PR #1). Operador: autenticación de `/cdc` y del dashboard, política de URL
de webhook (PR #34). Gateway: autenticación obligatoria (PR #16). Exportación: reglas de red y firma (PR #18, #19).

---

## 9. Plan propuesto y decisiones que necesito

Orden: **primero lo que expone a clientes, luego los contratos, luego el cableado, luego las reescrituras.**
Tamaños: S = días, M = 1 a 3 semanas, L = más de un mes. Son estimaciones.

| Fase | Contenido | Tamaño |
|---|---|---|
| **P0. Seguridad inmediata** | OllinAI #7 (con la clave puesta). Reemplazar el ClusterRole compartido de titanops (S3). Quack: manejador `/health`, quitar `:latest` y reducir privilegios donde se pueda (S4). Earthworm: autenticación de ingesta y `CheckOrigin` (S5). Proteger las rutas stub de OllinAI o desactivarlas (S6). Salida de la llave IAM y rol por Lambda (S7). Añadir LICENSE | M |
| **P1. Contratos** | `titanops-events` (tipos y esquema sin E/S). Proto como fuente con código generado. Un mapa de severidad. Estándar de API (D7) y OpenAPI. Reparar el contrato con OllinAI | M |
| **P2. Cableado** | Motor de correlación recibe eventos. Gateway lee de él (puerto de almacenamiento). `/readyz`. Backends reales en `main.go`. PostgreSQL y auditoría encadenada. Máquina de estados de acciones (D4) | L |
| **P3. Topología por privilegio** | Núcleo, agentes y actuadores (sección 5). Identidad y mTLS entre ellos (D5) | L |
| **P4. Reescrituras** | Solo las que lo justifiquen tras la validación de estrategia (`docs/strategy-positioning.md`): ebeecontrol a Go, backend de OllinAI a Go, un solo guarda compartido | L |

**Transversales:** modelo de amenazas (D11), observabilidad propia (D14), cadena de suministro (D17).

### Decisiones que necesito de ti

1. **¿Estás de acuerdo con el monolito modular + agentes + actuadores por privilegio** (sección 5) y con descartar los microservicios que sugiere el chart?
2. **¿El contrato de eventos va primero?** (P1 antes que P2). Es mi recomendación.
3. **ClusterRole compartido:** ¿lo reemplazo ya por roles mínimos por componente (P0), aunque el flujo no esté cableado?
4. **Earthworm, Quack y Tlapix:** ¿les agrego autenticación y reducción de privilegios ahora, o esperas a la decisión de portafolio (sección 5 de la estrategia, donde propuse revisar Tlapix)?
5. **Licencia:** ¿cuál? Bloquea la publicación y condiciona la integración con Koney (AGPL).
6. **OllinAI:** además de #7, ¿protejo o desactivo las rutas stub (S6) ahora?

---

## Qué no pude verificar

- El interior de `modules/earthworm`, `modules/ebeecontrol` y `modules/ollinai` de titanops, incluido si sus clientes HTTP pasan por `export.Fetcher`.
- Si `ModuleID` llega a `LocalProvider` desde alguna entrada externa.
- Las rutas de OllinAI de integraciones, equipos, servicios, suscripciones y ajustes (solo `grep`).
- Cómo autentica el agente Rust contra el colector.
- Si ebeecontrol tiene un servidor HTTP para el puerto 8080 del chart (no encontré un `listen`).
- Los permisos de la `quack-sa` y el ClusterRole del operador en detalle.
- Si hay SBOM o escaneo en repos que no revisé a fondo.
