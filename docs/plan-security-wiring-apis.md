# Plan: seguridad, cableado y APIs

Fecha: 2026-12-08. Actualizado: 2026-12-09 (estado de F1.5, F1.6, F1.8 y F5). Está en español. Estado: **propuesta**. Parte de la [revisión de arquitectura](architecture-review-2026-12.md)
y de las decisiones del dueño del proyecto:

- Hay que cablear la plataforma y arreglar las APIs.
- El contrato de eventos va **antes** del cableado.
- Reemplazar el ClusterRole compartido por roles mínimos (hecho en PR #26).
- Controles de granularidad fina en todos los componentes.
- Licencia Apache 2.0. IaC con OpenTofu.
- **No se sale a producción sin estar cubiertos.** Si hace falta refactorizar o construir funciones nuevas, se planea.

Tamaños: S = días, M = 1 a 3 semanas, L = más de un mes. Son estimaciones sin validar.

---

## 1. Puerta de producción

Nada se considera "producción" hasta que cumpla **todo** esto. Es una lista de verificación, no un deseo.

| # | Requisito | Hoy |
|---|---|---|
| G1 | Todo endpoint (HTTP, WebSocket, gRPC) autentica, o está documentado como público y sin datos | Parcial: earthworm (#7, #8), tlapix (#3) y quack `/decisions` (#3) ya autentican. Faltan NATS y gRPC del chart. El canal de agentes con mTLS está construido en la rama de F3.8 (🟡, sin merge, sin clúster) |
| G2 | Autorización por rol y por acción, con mínimos privilegios | Parcial: gateway tiene `viewer` y `operator` |
| G3 | TLS en todo tráfico que lleve credenciales o datos operativos | Falla: gateway en HTTP plano |
| G4 | RBAC de Kubernetes mínimo, verificado en CI | **Hecho en titanops** (PR #26). Falta en quack, earthworm |
| G5 | Ningún contenedor privilegiado sin una justificación escrita y las capacidades mínimas | Falla: quack (`privileged`, `hostPID`, `hostNetwork`) |
| G6 | Imágenes fijadas por digest, no `:latest`, sin root salvo justificación | Falla: quack, earthworm, tlapix demo |
| G7 | Secretos fuera de `values.yaml` y de variables en texto plano | Falla: `authToken`, `hecToken`, `apiToken` en values |
| G8 | Auditoría **durable y a prueba de manipulación** | Falla: en memoria |
| G9 | Valores seguros por defecto: observar, no actuar | Cumple en ebeecontrol y chart. Falta quack y earthworm |
| G10 | Aprobación humana (L3) antes de toda acción que cambie la carga del cliente | Falla: no existe |
| G11 | Reversa (`undo`) de toda acción ejecutada | Falla: no existe |
| G12 | Límites de tasa, de tamaño de cuerpo y de memoria en toda entrada | Falla: en la mayoría |
| G13 | Modelo de amenazas escrito, con revisión | Parcial: [threat-model](threat-model.md) v0.1 escrito (F1.11). Falta la revisión por alguien que no lo escribió y confirmar las seis fronteras |
| G14 | Cadena de suministro: acciones fijadas por SHA, SBOM, firma de imágenes, escaneo de vulnerabilidades y de secretos | Parcial: en titanops las acciones están fijadas por SHA y hay `govulncheck`, `npm audit`, gitleaks, licencias, DCO y SBOM en `supply-chain.yml` (sin ejecutar aún en GitHub Actions). Faltan los demás repos y la firma de imágenes |
| G15 | `LICENSE`, `SECURITY.md` y un canal para reportar vulnerabilidades en cada repo | Falla: faltan `LICENSE` en titanops, tlapix, earthworm |
| G16 | Un recorrido de punta a punta en un clúster real, con controles negativos | Parcial: el canal de agentes (B1) tiene un recorrido en kind con controles negativos (e2e-kind, ejecuciones 52680738155 y 52685492699). Faltan aprobación, ejecutor y auditoría |
| G17 | Revisión de seguridad independiente antes de la primera versión estable | Pendiente |
| G18 | Plan de respuesta a incidentes y de rotación de credenciales | Pendiente |

---

## 2. Frentes de trabajo

### F1. Seguridad inmediata (P0)

Cada punto es un PR pequeño con su prueba, por repo. Se agrupan por riesgo, no por repo.

| Id | Tarea | Repo | Criterio de aceptación | Tamaño |
|---|---|---|---|---|
| F1.1 | ClusterRole mínimo y comprobación en CI | titanops | **Hecho:** PR #26 | S |
| F1.2 | Fusionar OllinAI #7 y poner la clave de cifrado | OllinAI- | Colector exige firma, tenant sale de la integración, secretos cifrados | S |
| F1.3 | Proteger o desactivar las rutas stub (ver sección 4) | OllinAI- | Ninguna ruta devuelve datos inventados ni acepta llamadas sin sesión y tenant | S |
| F1.4 | Quitar la llave IAM de la salida de Terraform, un rol por Lambda | OllinAI- | `terraform output` no contiene secretos. Roles con mínimos verbos y sin `Scan` general | M |
| F1.5 | Earthworm: token en `/api/heartbeat`, `/api/ebpf/events` y WebSocket, `CheckOrigin` con lista de orígenes | earthworm | Sin token válido: 401. Origen no listado: rechazado. Prueba que un latido falso no llega a la detección. **Hecho:** earthworm PR #7. El panel usa un token de portador (PR #8) | M |
| F1.6 | Quack: manejador `/health`, token en `/decisions`, `MCPAuthRequired` en `true` por defecto, imagen fijada por digest | quack | El probe responde. Sin token: 401. Despliegue sin `:latest`. **Parcial:** quack PR #3 agrega `/health`, exige token en `/decisions` y rechaza enlaces no loopback sin autenticación. **Falta** fijar la imagen por digest | S |
| F1.7 | Quack: reducir privilegios a las capacidades necesarias (probar si sched_ext lo permite sin `privileged`) | quack | Lista de capacidades justificada, o una nota explicando por qué no se puede. Se prueba en un nodo con kernel 6.12 | M |
| F1.8 | Tlapix: autenticación del panel web y de `/metrics`, Ingress apagado por defecto | tlapix | Sin token: 401. Prueba de chart que Ingress está desactivado. **Hecho:** tlapix PR #3 (también XSS del panel) | S |
| F1.9 | Gateway de titanops: TLS (o aviso explícito de que debe ir tras TLS), registro de fallos de autenticación, límite de tasa | titanops | Intentos fallidos aparecen en el log con IP e identidad. Límite por identidad. **Hecho (🟡, sin probar en clúster):** TLS opcional, aviso en HTTP plano, log de fallos con IP e identidad, límites por IP, identidad y fallos, valores Helm ([gateway-auth](gateway-auth.md)) | M |
| F1.10 | `LICENSE` Apache 2.0, `NOTICE`, `SECURITY.md` en cada repo | todos | Los repos que hoy dicen MIT se alinean. **Ver pregunta de licencia en la sección 6** | S |
| F1.11 | Modelo de amenazas inicial (STRIDE por frontera) | titanops | Documento con las 6 fronteras y sus controles. **Parcial (⚪ hasta la revisión):** [threat-model](threat-model.md) v0.1 escrito con STRIDE por frontera. El plan no listaba las seis fronteras, así que el documento propone: agente a núcleo, llamadores a la API, núcleo a actuadores a Kubernetes, núcleo a destinos de exportación, SaaS y tenants, cadena de suministro. Sin revisión independiente y sin controles medidos en clúster | M |
| F1.12 | CI: acciones fijadas por SHA, `govulncheck`/`cargo audit`/`npm audit` que bloquean, escaneo de secretos, SBOM | todos | Un job falla ante una vulnerabilidad alta | M. **Parcial:** titanops en rama `ci/supply-chain-hardening` (acciones por SHA, `supply-chain.yml`, excepciones con caducidad, [supply-chain-security](supply-chain-security.md)). Probado en local: el gate falla con una vulnerabilidad sembrada, una excepción vencida o un commit sin `Signed-off-by`. Pendiente: primera ejecución en GitHub Actions y los demás repos |

### F2. Contrato de eventos y APIs (P1, antes del cableado)

**Módulo `titanops-events`:** tipos de dominio y esquema, sin E/S. `titanops-export` pasa a ser un adaptador que lo importa.

Decisiones concretas del contrato (para revisar):

| Tema | Propuesta | Por qué |
|---|---|---|
| Fuente de verdad | `proto/` con código generado (buf) en Go y TypeScript. El dashboard deja de copiar tipos a mano | Hoy hay cuatro definiciones |
| Envoltorio | CloudEvents 1.0, tipo `io.titanops.event.v1` (ya implementado en el webhook, PR #19) | ADR 0001 |
| Severidad | Cinco niveles: `informational`, `low`, `medium`, `high`, `critical`, más `unspecified`. Un solo mapa. Tlapix y los demás convierten en su borde | Hoy: 0-3, 0-5 y cadenas libres |
| Módulo | Cadena validada contra un registro, no un enum cerrado | El enum no incluye OllinAI y cada módulo nuevo exigiría regenerar |
| Confianza | `double`, 0 a 100, en todas partes | Hoy: `double`, `int` y `float64` |
| ID de evento e incidente | UUID v7 (ordenable por tiempo, sin colisiones) | Hoy `inc-<UnixNano>` puede chocar |
| Identidad del emisor | El campo `module` lo fija el núcleo según la identidad autenticada del canal. El emisor no lo puede elegir | Hoy un módulo puede suplantar a otro |
| Versionado | `…v1` en el tipo. Cambio incompatible = `…v2` en paralelo | Compatibilidad |
| Pruebas | Archivos dorados por tipo de evento y una prueba de compatibilidad hacia atrás | |

**Estándar de API** (aplica a gateway y a toda API nueva):

| Tema | Regla |
|---|---|
| Versión | `/v1/...` |
| Especificación | OpenAPI como fuente. Cliente TypeScript generado para el dashboard |
| Errores | `application/problem+json` (RFC 9457), con `type`, `title`, `status`, `detail` |
| Códigos | 400 validación, 401 sin identidad, 403 sin permiso, 404 no existe, 409 conflicto de estado, 422 semántica, 429 límite |
| Paginación | Cursor, tamaño máximo fijo |
| Idempotencia | `Idempotency-Key` en toda operación que cambia estado |
| Entrada | Límite de cuerpo, `DisallowUnknownFields`, formatos de ids validados |
| Salud | `/livez` y `/readyz`, sin autenticación y sin datos. Una sola ruta de salud de módulos, con datos reales |
| Límites | Por identidad, con `Retry-After` |
| Auditoría | Toda escritura registra identidad, acción y resultado |

Tareas:

| Id | Tarea | Tamaño |
|---|---|---|
| F2.1 | Crear `titanops-events`, esquema proto y generación. **Hecho (🟡, PR en revisión):** módulo `shared/titanops-events`, esquema nuevo sin carga libre (evidencia acotada), validación con límites, CloudEvents, archivos dorados y pruebas de propiedades, job de CI que revisa el código generado. Acepta UUID v4 o v7 hasta que los emisores migren. Nadie emite este evento todavía. Detalle y reparto en PR: [f2-contract-plan](f2-contract-plan.md) | M |
| F2.2 | **Hecho en parte (🟡, pasos 2a a 2d, sin ejecutar de punta a punta):** el pipeline de export, el bus del kernel, `correlation` y el almacén de incidentes del gateway usan `events.Event` e `events.Incident` (confianza 0 a 100, id UUID v7). `ApplyIdentity` y `CheckWire` están en la ruta de ingreso de `correlation`. El JSON de `/api/correlations` no cambia (prueba dorada). `go vet` y `go test -race` pasan en los 16 módulos. **Falta** (el gate H1 no se cumple): los módulos del repo (earthworm, ebeecontrol, ollinai), `eval/runner` y `testutil` aún construyen `export.Event`, que se convierte en `kernel.Emit` con `export.FromLegacy`; las formas REST `AutonomousAction`, `AuditEntry` y `CorrelatedIncident` siguen (F2.4b); el cuerpo NATS de ollinai sigue en JSON propio; los cuatro repos hermanos son F2.3. Detalle: [f2-2-event-inventory](f2-2-event-inventory.md) | M |
| F2.3 | Convertir la salida de cada módulo al evento neutral (tlapix, quack, earthworm, operador). **Hecho en parte (🟡, una rama por repo, sin push, sin ejecutar de punta a punta):** los cuatro repos usan `titanops-events` v0.2.0 y tienen un emisor apagado por defecto (`TITANOPS_EVENTS_MODE`, `_URL`, `_TOKEN_FILE`), con `trust_level` `unauthenticated`. quack `f0c74bf`, earthworm `f0ed568`, db-sensor-operator `5d6388c` (sin el evento de cambio de fase; la suite envtest no corrió, el cableado solo compila), tlapix `1d7e69c` (solo eventos de acción cableados). **Falta:** nadie recibe estos eventos (no hay endpoint de ingreso hasta F3, ni autenticación del emisor hasta F3.8); los módulos del repo (earthworm, ebeecontrol, ollinai), `eval/runner` y `testutil` siguen construyendo `export.Event`. Detalle: [f2-contract-plan](f2-contract-plan.md) | M |
| F2.4 | Gateway `/v1` con el estándar y OpenAPI. Cliente generado en el dashboard. **F2.4a hecho (propuesta, 🟡 documento):** [api-standard](api-standard.md) y [`api/openapi/titanops-v1.yaml`](../api/openapi/titanops-v1.yaml) (OpenAPI 3.1, validado con Redocly CLI a mano, sin job de CI). El 2026-12-10 el dueño aceptó las propuestas como **provisionales** (A14 a A16 siguen "Proposed (provisional)", no Decided). **F2.4b parte 4b-1 hecha en parte (🟡, rama `feat/f2-4b-1-gateway-v1`, sin push, sin ejecutar en un clúster):** el gateway sirve `/v1` para cada operación `built-legacy`, con errores `problem+json`, scopes por ruta (mapeados desde viewer y operator, ver [gateway-auth](gateway-auth.md)), envoltorio `{items}`, límites de tamaño y de tipo de contenido, cabeceras de seguridad y sin CORS; las rutas `/api/*` siguen como alias con `Deprecation`, `Sunset` (2027-06-30) y `Link`; las rutas planificadas responden `501`; una prueba de conformidad con el OpenAPI corre en CI. **F2.4b parte 4b-2 hecha (🟡, rama `feat/f2-4b-2-pagination-idempotency`, sin push, sin ejecutar en un clúster):** paginación por cursor firmado con HMAC (clave `TITANOPS_GATEWAY_CURSOR_KEY`, desde un Secret; sin clave las rutas paginadas responden `503 pagination_unavailable`), `Idempotency-Key` obligatoria en approve, reject, pause y resume (almacén **en memoria**: se pierde al reiniciar y no se comparte entre réplicas, hasta F3.6), `ETag` en la explicación y en las respuestas de approve y reject, `If-Match` obligatorio en approve (`428`, `412`). **F2.4b parte 4b-3 hecha (🟡, rama `feat/f2-4b-3-authz-scopes`, sin push, sin ejecutar en un clúster):** cada escritura denegada con `403` por un llamante autenticado deja una entrada de auditoría (`outcome: denied`, identidad del token, id de solicitud; nunca el token), cabeceras `RateLimit-Limit`, `RateLimit-Remaining` y `RateLimit-Reset` en las respuestas `/v1` autenticadas, rechazo al arrancar de un rol que tenga `actions:propose` y `actions:approve` (solo preventivo: los tokens llevan un rol, no scopes), prueba matriz de scopes por ruta con pruebas de mutación, y `/v1/info` ya recibe datos de `cmd/titanops`. **Endurecimiento de aprobaciones (🟡, rama `fix/gateway-v1-review-followups`, sin push):** solo una acción `pending` puede aprobarse o rechazarse (`409 state_conflict` en otro caso), cambio atómico y un candado compartido por `/v1` y `/api/overrides`; la ruta legada no tenía `If-Match` (desde F2.4c responde `410`; con la variable de rollback sigue sin `If-Match` y deja una marca en la auditoría); una clave de cursor débil se rechaza igual que una ausente (las rutas paginadas siguen en `503`). El estado sigue en memoria (almacén persistente con cadena de hashes: F3.6, F3.7). 🟢 Límites de recursos (probados, en memoria): claves de idempotencia acotadas por identidad (1000) y en total (10000), una identidad solo expulsa sus propias claves y recibe `429` si todas siguen en curso; auditoría acotada a 100000 entradas, las `denied` se expulsan primero, con contador `X-Audit-Evicted-Total` y entrada marcadora; una repetición devuelve su propio `request_id` y `X-Original-Request-Id` con el original. 🟡 Los contadores aún no son métricas. **F2.4c hecho (🟡, ramas `feat/f2-4c-dashboard-client` y `feat/f2-4c-2-legacy-overrides-gone`, sin push, sin ejecutar en un navegador ni en un clúster):** cliente TypeScript generado desde el OpenAPI (`tools/openapits`, `scripts/gen-dashboard-client.sh --check` en CI), el dashboard usa solo `/v1` con `Idempotency-Key` e `If-Match`, y `POST /api/overrides` responde `410 Gone` (`TITANOPS_GATEWAY_LEGACY_OVERRIDES=enabled` lo reactiva solo para rollback); los alias `GET` de solo lectura siguen hasta 2027-06-30. **Falta:** auditoría de escrituras que fallan tras autorizar y de `401`; auditoría durable (F3.6, F3.7); reparar el contrato de OllinAI (F2.5); aprobaciones reales (F4); ingreso de eventos (F3) | M |
| F2.5 | Reparar el contrato con OllinAI: endpoints reales y autenticación por API key en OllinAI, adaptador de titanops alineado | M |

### F3. Cableado (P2)

Objetivo: un evento entra por una punta y sale por la otra, sin partes simuladas. Se prueba con una prueba de punta a punta en Go.

| Id | Tarea | Aceptación | Tamaño |
|---|---|---|---|
| F3.1 | El emisor del kernel alimenta `engine.Ingest`. **Hecho (🟡, rama `feat/f3-1-kernel-to-engine`, sin push, sin ejecutar en un clúster):** `cmd/titanops` usa un emisor que llama a `engine.Ingest` (confianza `internal`, solo por el kernel) y luego exporta; `Correlate` corre cada `TITANOPS_CORRELATION_INTERVAL` (5 s por defecto, mínimo 1 s); `Correlate` ya no duplica incidentes y el motor acota incidentes (10000) y eventos de la ventana (50000). Prueba de integración kernel, motor, incidente con dos módulos falsos. ⚪ Ningún módulo real emite todavía (los módulos del repo registrados no emiten en `Start`; los repos hermanos usan el emisor F2.3, apagado por defecto). Un incidente necesita eventos de 2 o más módulos distintos con el mismo nodo, pod y namespace. No hay endpoint de ingesta de red | Un evento de módulo produce un incidente | S |
| F3.2 | El gateway lee de un puerto de almacenamiento que implementa el motor (se acaban los stores vacíos y las "salud" inventadas). **Hecho para incidentes (🟡, rama `feat/f3-2-gateway-reads-engine`, sin push, sin ejecutar en un clúster):** el gateway define el puerto `IncidentStore` (`gateway/ports.go`: consulta acotada a 10000, orden total por clave e id, posición por keyset, errores devueltos); el store en memoria y el adaptador del motor (`cmd/titanops/incident_store.go`) pasan la misma suite de contrato (`gateway/storetest`, reutilizable para PostgreSQL en F3.6). `/v1/incidents` y `/api/correlations` leen por el puerto; un fallo del store es 503 `problem+json` sin detalles internos; un incidente que no pasa `CheckIncident` se omite y se cuenta. La salud de módulos se lee del kernel desde F3.3 (fila siguiente). La paginación sigue en el gateway sobre la lista acotada (la posición del puerto aún no la usa el handler) | `/v1/incidents` muestra el incidente de F3.1 | M |
| F3.3 | Salud real de módulos desde el kernel. **Hecho (🟡, rama `feat/f3-3-module-health`, sin push, sin ejecutar en un clúster):** se eliminó el `HealthStore` sembrado; el gateway define el puerto `ModuleHealthSource` y no guarda salud propia; `cmd/titanops/health_source.go` lo respalda con `RuntimeKernel.ModuleStatuses` (estado de ciclo de vida, `HealthCheck` solo de módulos en ejecución, hora del último evento acotada a módulos registrados). Un módulo detenido, fallido o sin arrancar es `unhealthy` con `module state: <estado>` en `message`, sin valor nuevo en el enum. `/v1/modules/health`, `/api/health` y `/api/modules/health` leen la misma fuente; sin fuente o con error responden 503 sin detalles. 🟢 Pruebas del kernel, del gateway y de integración (kernel real, `StopAll`, autenticador real); una mutación (adaptador siempre sano) hace fallar la prueba de integración. ⚪ La salud real depende del `HealthCheck` de cada módulo, que hoy corren con datos simulados | `/v1/modules/health` refleja un módulo detenido | S |
| F3.4 | `/readyz`, variables de entorno que coinciden con el chart, y se eliminan los Deployments de correlación y NATS (ADR 0004). **Hecho (🟡, rama `feat/f3-4-readyz-chart`, sin push, sin ejecutar en un clúster):** `/livez` y `/readyz` públicos y construidos (`/readyz` da 503 hasta que el proceso termina de arrancar y vuelve a 503 al empezar el apagado; `/healthz` queda como alias obsoleto de `/livez`); el binario lee `TITANOPS_CLUSTER_NAME` (con `TITANOPS_CLUSTER_ID` como respaldo), `TITANOPS_GATEWAY_PORT` (gana `TITANOPS_HTTP_ADDR`), `TITANOPS_MODEL_DIR`, `TITANOPS_CORRELATION_TIME_WINDOW`, `_CONFIDENCE_THRESHOLD` e `_INTERVAL` (un valor inválido detiene el arranque), y acepta `TITANOPS_OTLP_ENDPOINT` sin usarlo hasta F3.5; el chart ya no tiene los Deployments ni Services de correlación y event-bus, ni `TITANOPS_CORRELATION_URL` ni `TITANOPS_EVENT_BUS_URL`, y `ollinai.natsUrl` es obligatorio si OllinAI está activo; las sondas usan `/livez` y `/readyz`. 🟢 `helm lint`, `helm template`, una prueba en Go que arranca la lógica del binario con las variables del chart renderizado y una prueba que falla si el chart fija un nombre que el código no lee; mutaciones comprobadas. ⚪ Sin ejecutar en un clúster; con mTLS las sondas siguen siendo `tcpSocket`. Ver [configuration](configuration.md) | `helm template` + arranque del binario con esos valores pasa los probes | S |
| F3.5 | Backends de exportación reales en `main.go` (los de PR #18/#19) con configuración y secretos por referencia | El receptor de prueba verifica la firma CloudEvents | M |
| F3.6 | PostgreSQL: incidentes, acciones, aprobaciones, auditoría. Migraciones | Reiniciar el pod no pierde datos. Dos réplicas lo comparten (o una sola activa con elección de líder) | L |
| F3.7 | Auditoría encadenada por hash y exportable | La verificación detecta una fila alterada | M |
| F3.8 | Canal de agentes hacia el núcleo (gRPC con mTLS y el campo `module` fijado por identidad). **Hecho en parte (🟡, rama `feat/f3-8-agent-channel`, sin push, sin ejecutar en un clúster):** servicio `AgentChannelService.Ingest` (módulo nuevo `shared/titanops-agentchannel`, esquema `proto/titanops/agent/v1/agent.proto`), TLS 1.3 con certificado de cliente obligatorio, una identidad por módulo (un solo URI SAN `spiffe://<dominio>/ns/<namespace>/sa/<serviceaccount>`), el `module` sale del certificado, ventana de repetición (65 min), límites de tasa, flujos y tamaño, y cola acotada hacia `Engine.IngestWire`. Apagado por defecto y falla cerrado. El chart agrega Service, objetos de cert-manager opcionales (renderizados, no aplicados) y una NetworkPolicy opcional, sin Role. Pruebas unitarias y de integración con `-race` (agente falso sin certificado rechazado en el handshake), fuzz del SAN y 59 mutantes (56 eliminados, 3 equivalentes documentados). El dueño aceptó dos valores provisionales: certificados de cert-manager con una CA local del clúster, y alcance servidor primero con los clientes de los hermanos en PRs posteriores más un cliente de referencia en Go (decisión A20). **Falta:** clientes en los repos hermanos (tlapix, quack, earthworm y db-sensor-operator), ejecución en un clúster con cert-manager real (los YAML no se validaron contra los CRD), prueba de carga, endpoint de métricas (F3.5) y segunda señal más aprobación (F4): dos certificados de módulo robados bastan para pasar la guarda del motor (`MinTrustedModules = 2`), y hoy nada actúa porque el ejecutor de producción falla toda acción. Detalle: [agent-channel](agent-channel.md) | Un agente falso sin certificado es rechazado (🟡 prueba de integración, no un clúster) | L |
| F3.9 | Correcciones del kernel: candados, límites de goroutines con `recover`, suscripciones que se liberan, reinicio de módulos fallidos | Pruebas con `-race` y de inyección de pánico | M |
| F3.10 | **Prueba de punta a punta:** evento falso de módulo → incidente → API → aprobación → ejecutor de prueba → evento firmado recibido → auditoría verificada. **Primera mitad hecha (🟢 solo para este alcance; rama `feat/e2e-kind-agent-channel`; ejecuciones verdes [run 52680738155](https://github.com/mercadoalex/titanops/actions/runs/52680738155) y [run 52685492699](https://github.com/mercadoalex/titanops/actions/runs/52685492699), 2026-12-30):** workflow `E2E kind (agent channel)` con kind y cert-manager reales que cubre evento de módulo → canal → incidente → API, con un verificador propio (no código real de quack ni earthworm). Mostró mTLS con cert-manager v1.22.0, identidad desde el certificado, rechazo de sin certificado, otra CA y ServiceAccount desconocida, correlación de dos módulos, rotación de certificados de cliente y servidor, y NetworkPolicy aplicada en kindnet. **Falta:** desplegar la imagen real de earthworm como cliente (PR #24 fusionado; siguiente paso), quack real, y la segunda mitad (aprobación, ejecutor, evento firmado y auditoría: F4, F3.7, siguen ⚪). La fila completa sigue sin estar hecha. [e2e-kind](e2e-kind.md) | Pasa en CI | M |
| F3.11 | Servidor MCP de solo lectura (`cmd/titanops-mcp`, stdio) sobre el gateway `/v1`, con un token `viewer`. **Hecho (🟡, rama `feat/mcp-server-gateway`, sin push, sin ejecutar en un clúster, sin un cliente LLM real):** siete herramientas de lectura, envoltura de salida no confiable, sanitizador, límites de tamaño y de tasa, pruebas contra los manejadores reales del gateway en memoria ([mcp-server](mcp-server.md), [threat-model](threat-model.md) B2.MCP). No tiene herramienta de escritura | Correr contra un gateway en kind con un cliente MCP real. `search_events` espera a que `GET /v1/events` deje de responder `501` | M |

### F4. Aprobación y reversa (L3), nuevas funciones

Hace falta construir esto para cumplir G10 y G11. No existe hoy.

| Id | Qué | Tamaño |
|---|---|---|
| F4.1 | Máquina de estados de acciones: `proposed` → `approved` / `rejected` / `expired` → `executing` → `succeeded` / `skipped` / `failed` → `reverted`. Transiciones validadas, cada una auditada con identidad | M |
| F4.2 | Aprobación con identidad real, caducidad (por ejemplo 15 minutos sin aprobar = `expired`, no se ejecuta) y notificación por webhook firmado | M |
| F4.3 | Vista previa del radio de impacto en la propuesta (qué pod, qué namespace, qué se corta) | S |
| F4.4 | `undo` por acción: quitar la NetworkPolicy y la etiqueta. Probado | M |
| F4.5 | Primer actuador (aislamiento de pod) con su propio ServiceAccount y Role por namespace, que vuelve a comprobar la guarda | M |
| F4.6 | Una sola implementación de guarda compartida (hoy son tres) | M |
| F4.7 | Herramienta MCP `propose_action` (solo diseño en [mcp-server](mcp-server.md#design-of-propose_action-planned)). Necesita antes: el alcance `actions:propose` sin `actions:approve` para una identidad de agente, `identity_kind: agent` en la auditoría, cuotas por identidad y los puntos F4.1 a F4.3. Al fusionarla se crea la frontera B7 del [modelo de amenazas](threat-model.md#9-review-cadence) | M |

### F5. Cuña de eBeeControl, ajustada

Cambios respecto a `WEDGE-E2E.md` (ebeecontrol, PR #3 ya fusionado). **Editado y fusionado en ebeecontrol PR #4** (2026-12-09):

- **M2** deja de ser "montar el señuelo con código propio" y pasa a **aplicar una `DeceptionPolicy` de Koney** (ver sección 3).
- **M5** (aprobación) se alinea con F4.1 a F4.4.
- **M7** (evento firmado) usa el contrato de F2.
- Se agrega un control negativo: un acceso legítimo y esperado al señuelo (por ejemplo un respaldo) no debe aislar el pod sin aprobación.

---

## 3. Orden y dependencias

```
F1 seguridad inmediata  ─┬─> (siempre en paralelo, no espera a nadie)
F2 contrato y APIs      ──> F3 cableado ──> F4 aprobación y reversa ──> F5 cuña medida ──> G16
                                  └────────> G8 auditoría durable (F3.6, F3.7)
```

| Hito | Contiene | Se puede decir |
|---|---|---|
| H1 | F1 completo, F2.1, F2.2 | Sin exposiciones conocidas abiertas. Eventos con un solo esquema. **Estado: no cumplido.** Queda un segundo esquema en uso (ver F2.2 arriba y [f2-2-event-inventory](f2-2-event-inventory.md)): los módulos del repo (earthworm, ebeecontrol, ollinai), `eval/runner` y `testutil` siguen construyendo `export.Event`, por eso `export.FromLegacy` y `export.ToLegacy` se quedan. F2.3 en los repos hermanos no cambia eso, y sus eventos aún no los recibe nadie (F3, F3.8) |
| H2 | F2 completo, F3.1 a F3.5 | La plataforma muestra datos reales. Las APIs cumplen el estándar |
| H3 | F3.6 a F3.10, F4.1 a F4.4 | Estado durable, aprobación y reversa. Prueba de punta a punta en Go |
| H4 | F4.5, F4.6, F5 | La cuña corre en un clúster real con controles negativos |
| H5 | G13, G14, G17, G18 | Puerta de producción cumplida |

Hasta H4 el producto se describe como **prototipo**. Hasta H5 no se ofrece como producción.

---

## 4. Rutas stub de OllinAI: qué son y qué hacer

Son cinco rutas en `main` que **parecen funciones pero no lo son**:

| Ruta | Qué hace hoy | Riesgo |
|---|---|---|
| `POST /api/gates/deploy` | Calcula un veredicto con puntuaciones que **manda quien llama**. No usa sesión ni tenant | Cualquier usuario puede obtener un "proceed". Si un pipeline lo trata como compuerta, es una compuerta falsa |
| `GET/POST /api/rules`, `/api/rules/bundles` | Devuelve datos fijos (incluida una URI de ECR inventada) | Engaña a quien la use y es un hueco de acceso entre tenants cuando se conecte a datos reales |
| `GET/POST /api/predictions` | Devuelve registros fijos | Igual |
| `GET/PUT/DELETE /api/settings/residency` | Valida formatos y **simula** el resto. Está pensada para guardar ARNs de roles de IAM de clientes | Cuando se complete, aceptaría un ARN de un atacante sin autenticar |

**Opciones:**

| Opción | Ventaja | Costo |
|---|---|---|
| Proteger (autenticación, tenant, validación) | Conserva el andamiaje | Trabajo en rutas que aún no hacen nada real. Dan una falsa apariencia de función |
| **Desactivar** (devolver `501 Not Implemented` con una bandera de funciones) | Honesto. Cierra el riesgo hoy. Se reactivan cuando haya implementación real y tenant | Hay que ajustar pruebas que verifican las respuestas fijas |
| Dejarlas | Cero trabajo | Riesgo latente y mensaje engañoso |

**Mi recomendación:** desactivar `rules`, `bundles`, `predictions` y `residency` (501), y **proteger** `gates/deploy`
(sesión, tenant, esquema zod y calcular las puntuaciones en el servidor, no tomarlas de quien llama), porque su lógica
sí es real y puede usarse. Se hace en un PR aparte de OllinAI #7, después de fusionarlo.

---

## 5. Lo que hay que construir de nuevo (no hay en el código hoy)

| Función | Para qué | Frente |
|---|---|---|
| Aprobación humana con caducidad | G10 | F4 |
| Reversa de acciones | G11 | F4 |
| Auditoría con cadena de hashes | G8 | F3.7 |
| Canal autenticado agente → núcleo | G1 | F3.8 (🟡 construido en rama, sin clúster, ver [agent-channel](agent-channel.md)) |
| Actuadores por clase de acción | ADR 0004 | F4.5 |
| Almacén PostgreSQL | G8, robustez | F3.6 |
| Modelo de amenazas | G13 | F1.11 (v0.1 escrito, falta revisión) |
| SBOM y firma de imágenes | G14 | F1.12 (SBOM CycloneDX hecho en titanops, 🟡; firma de imágenes ⚪ hasta que se publiquen imágenes) |

## 6. Decisiones pendientes que bloquean tareas

| Decisión | Bloquea | Pregunta |
|---|---|---|
| ~~Titular del copyright~~ | F1.10 | **Decidido:** Alejandro Mercado Peña (por ahora) |
| Procedencia de Quack | F1.10 en quack | **Revisada.** Quack no se reetiqueta. Ver la revisión en este mismo PR y en la política de código de terceros |
| ~~ADR 0004 (topología)~~ | F3.4, F3.8, F4.5 | **Decidido:** opción C por etapas, gRPC con mTLS |
| Identidad de agentes | F3.8 | Recomendación en ADR 0004: cert-manager con identidades tipo SPIFFE, SPIRE como mejora posterior. **Valor provisional aceptado por el dueño** (cert-manager con CA local del clúster). La plantilla del chart existe pero no se probó con un cert-manager real |
| ~~Rutas stub de OllinAI~~ | F1.3 | **Decidido:** desactivar `rules`, `bundles`, `predictions` y `residency`, y proteger `gates/deploy`, después de OllinAI #7 |
| Software propietario (Vercel, Splunk, Dynatrace, DynamoDB) | F1.4, S2, datos de OllinAI | **Regla acordada en principio (2026-12-30):** ver [ADR 0005](adr/0005-no-proprietary-software-required.md). DynamoDB queda **abierto**: ver [evaluación de DynamoDB](dynamodb-evaluation.md) |
