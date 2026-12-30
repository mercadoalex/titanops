# Plan: independencia del software propietario

Fecha: 2026-12-30. Está en español. Estado: **propuesta**. Nada de lo que describe este plan está implementado. Parte de
[ADR 0005](adr/0005-no-proprietary-software-required.md) (regla acordada en principio por el dueño el 2026-12-30), de su
inventario (apéndice A, 26 filas) y de la [evaluación de DynamoDB](dynamodb-evaluation.md). Complementa el
[plan de seguridad, cableado y APIs](plan-security-wiring-apis.md) y no lo reemplaza.

Decisiones del dueño que guían el plan:

- Quitar las dependencias propietarias: Splunk, Dynatrace, Vercel y las demás del inventario.
- Splunk y Dynatrace pueden pasar a **integraciones**, pero **no son prioridad**.
- DynamoDB se **evalúa** antes de decidir, porque el punto de vista es distinto.

Tamaños: S = días, M = 1 a 3 semanas, L = más de un mes. Son estimaciones sin validar. Las del ADR 0005 (sección 8) suman
unos 25 a 40 días sin DynamoDB.

---

## 1. Qué va primero y por qué

**Prioridad: dejar de *requerir* lo propietario.** Construir las integraciones de Splunk y Dynatrace como paquetes
mantenidos **no es prioridad**.

| Es prioridad | No es prioridad |
|---|---|
| Quack arranca sin Splunk | Un paquete o repo de integración Splunk con app y dashboards pulidos |
| El chart de ebeecontrol no lee `DYNATRACE_API_TOKEN` por defecto | Un paquete de integración Dynatrace con paridad de funciones |
| OllinAI se ejecuta sin Vercel | Migrar los workflows de despliegue de Dynatrace a su propio repo |
| Una interfaz de repositorio delante de DynamoDB | Elegir ya el destino final de datos (queda detrás de la puerta de decisión) |
| Una comprobación de independencia en CI (primero informativa) | Adaptadores nuevos de proveedores no pedidos |

Razón: quitar el requisito es lo que hace verdadera la frase "no se necesita software propietario". Mover el código a
integraciones solo ordena carpetas. Mientras tanto, el código de Splunk y Dynatrace puede quedarse donde está, siempre que
esté **apagado por defecto** y **fuera de `Validate()` y del chart por defecto**.

Lo que no se sabe todavía (ADR 0005, "Not verified"): paridad de funciones de Dynatrace sin Dynatrace, si el dashboard de
Quack necesita Splunk, licencias de los proveedores de nube y un e2e con todos los adaptadores apagados.

---

## 2. Orden de dependencias

```
P0 Comprobación de independencia (informativa) ─────────────────────────────┐
                                                                            │
P1 Quack sin Splunk ─────────┐                                              │
P2 ebeecontrol sin Dynatrace ┼─ independientes entre sí ──► P7 Comprobación bloqueante por repo
P3 titanops, tlapix, operador: verificar valores por defecto ┘              │
P4 OllinAI: fusionar #7, #8 y rehacer #9 ──► P5 OllinAI sin Vercel          │
P6 OllinAI: interfaz de repositorio (DynamoDB) ──► puerta de decisión ──► P8 Datos (A o B)
                                                                            │
P9 Integraciones Splunk y Dynatrace (después, sin prioridad) ◄──────────────┘
```

PRs que se pueden hacer **en paralelo** (no comparten archivos): P1 (quack), P2 (ebeecontrol), P3 (titanops, tlapix,
db-sensor-operator), P4 y P6 en OllinAI si se coordinan por archivo, y P0 (titanops). P5 depende de P4. P8 depende de P6 y de
la puerta de decisión. P9 depende de que P1 y P2 hayan sacado el código a un límite claro.

---

## 3. Trabajo por módulo

### P0. Comprobación de independencia (titanops, repo del núcleo)

Diseño en [ADR 0005, sección 7](adr/0005-no-proprietary-software-required.md). Nada está construido.

| Id | Tarea | Criterio de aceptación | Tamaño |
|---|---|---|---|
| P0.1 | Script en `scripts/` con lista de denegación versionada (`docs/independence/denylist.yaml`): prefijos de importación, paquetes, imágenes, hosts y variables (`@vercel/`, `SPLUNK_`, `DT_`, `DD_API_KEY`, `cockroachlabs`) | Falla si aparecen fuera de las carpetas de adaptadores. Empieza como informe sin bloquear | S |
| P0.2 | `helm template` con valores por defecto y sin valores de proveedor | Falla si la salida nombra un proveedor, monta un Secret de proveedor o fija una variable de proveedor | S |
| P0.3 | Prueba de arranque por defecto en cada módulo: configuración vacía llega a Ready | Habría atrapado el caso de Quack (`Validate()` rechaza un Splunk vacío) | S por repo |
| P0.4 | Puerta de licencias de dependencias (la herramienta de F1.12): falla ante BSL, SSPL, Elastic, Commons Clause y licencias desconocidas | Lista permitida igual a la de [third-party-code-policy](third-party-code-policy.md) | S |
| P0.5 | `docs/independence/exceptions.md` con dueño, motivo, reemplazo abierto y **fecha de vencimiento**. CI falla si una excepción vence | Una excepción vencida rompe el CI | S |
| P0.6 | e2e en kind con todos los adaptadores apagados y sin credenciales de proveedor, sobre [e2e-kind](e2e-kind.md) | El workflow pasa. Un segundo job opcional prueba un adaptador contra un servidor simulado | M |

Total P0: unos 4 a 6 días más 1 a 2 días por repo para conectarlo (estimación del ADR). **Riesgo:** una lista de denegación
con falsos positivos frena PRs. Por eso empieza informativa y pasa a bloqueante por repo (P7).

### P1. Quack sin Splunk

Hecho verificado: `config/config.go:88-96` exige `SPLUNK_HEC_URL`, `SPLUNK_HEC_TOKEN` y `SPLUNK_SEARCH_URL`, y `Validate()`
se llama en `config/config.go:79`. Quack **no arranca** sin Splunk.

| Id | Tarea | Criterio de aceptación | Tamaño |
|---|---|---|---|
| P1.1 | Quitar los tres campos de Splunk de `Validate()`. Splunk se activa solo si hay configuración explícita | Quack arranca con configuración vacía (prueba de P0.3) | S |
| P1.2 | Fuente de datos neutral: `Source` con Prometheus y OTLP como defecto (ya existe `neutral/`, ver [sources-and-enrichers](sources-and-enrichers.md)) | Una prueba con la fuente Prometheus y sin Splunk llega a una decisión | M |
| P1.3 | Las decisiones salen como eventos CloudEvents `io.titanops.event.v1` (contrato de F2) y por la ruta `/decisions` autenticada | Un evento de decisión llega al núcleo sin tocar Splunk | S |
| P1.4 | Splunk HEC, búsqueda y MCP pasan a un adaptador opcional. El modo AITK/DSDL (`engine/scorer_aitk.go`) se mueve fuera de `engine/`. El scorer local queda por defecto | `main.go:52` y `main.go:58-62` solo construyen Splunk si está activado | S a M |
| P1.5 | `splunk-app/` y los scripts de carga (`scripts/upload-metrics-to-splunk.sh`, `scripts/populate-dashboard.sh`) se **dejan donde están**, marcados como integración. Mudarlos a `integrations/splunk/` o a otro repo es P9 | README de Quack dice que Splunk es opcional y no prioritario | S |
| P1.6 | Sustituir el bloqueo de estado de Terraform en DynamoDB (`infra/main.tf:19-20`) por el bloqueo nativo del backend o documentar un backend abierto | Fila 4 del inventario cerrada. Menor | S |
| P1.7 | Dashboard por defecto sin Splunk (Grafana o el dashboard de titanops) | Solo si hace falta. Se decide tras comprobar si el dashboard requiere Splunk (no verificado) | M |

Total P1 sin P1.7: unos 4 a 6 días (ADR). **Licencias:** el nombre del módulo Go es
`github.com/patos-ufscar/ai-splunk-scheduler-priority` (`go.mod:1`). Quack mezcla MIT (código de "patos") con GPL para el
programa BPF. Esa mezcla no la crea este plan, pero **la vuelve visible**: antes de publicar Quack como parte del producto
Apache 2.0 hay que resolver cómo se distribuye el código GPL (separado, como programa distinto) y si el nombre del módulo y de
la organización sigue. Está en la lista de preguntas del dueño. **Riesgos:** la puntuación sin Splunk puede dar peores
decisiones (no medido). El cgroup ID de la escritura al planificador ya está marcado como pendiente en
[STATUS](STATUS.md).

### P2. ebeecontrol sin Dynatrace

Hechos verificados: el chart lee `DYNATRACE_API_TOKEN` siempre (`helm/ebeecontrol/templates/deployment.yaml:52-57`,
`secretKeyRef` incondicional). Gemini ya tiene alternativa (`src/index.ts:151`).

| Id | Tarea | Criterio de aceptación | Tamaño |
|---|---|---|---|
| P2.1 | El Secret y el `secretKeyRef` del chart se generan **solo** si el adaptador de Dynatrace está activado (`templates/deployment.yaml:52-57`, `templates/secret.yaml`, `values.yaml:111-121`) | `helm template` con valores por defecto no menciona Dynatrace (P0.2) | S |
| P2.2 | Contexto de servicios por defecto desde Kubernetes y Tetragon. `ContextEnricher` ya existe como interfaz (ver [sources-and-enrichers](sources-and-enrichers.md)). `DynatraceEnricher` (`src/context/dynatrace-enricher.ts`) pasa a ser un enriquecedor opcional | El agente arranca y produce un evento con contexto de Kubernetes sin ningún token | M |
| P2.3 | Entrada de métricas y registros por OTLP y Prometheus. La ingestión a Dynatrace (`src/dynatrace-ingestion/`) queda como adaptador de salida opcional | Un evento sale por el pipeline de titanops-export sin Dynatrace | M |
| P2.4 | Cliente MCP y feed de eventos de Dynatrace (`src/dynatrace/`, `src/index.ts:11,17,23-24,36,48-49`) detrás de la misma bandera de adaptador. `src/config.ts:63,105` ya no los exige | Prueba de arranque con configuración vacía | M |
| P2.5 | Gemini y Vertex AI detrás de una interfaz de modelo. Por defecto, generación basada en reglas o local | Con `GEMINI_API_KEY` ausente el reporte se genera igual. Ya hay un respaldo en `src/index.ts:151` | S |
| P2.6 | CI y despliegue: secretos de Dynatrace en `.github/workflows/deploy.yml` y la URL de `ollin-ai.vercel.app` en `ci.yml:56` pasan a ser configurables | Ningún workflow por defecto falla sin secretos de Dynatrace | S |
| P2.7 | El Terraform de GKE (`terraform/main.tf`) queda como **ejemplo**, no como única ruta | Documentado como ejemplo | S |

Total P2: unos 6 a 10 días más 2 a 3 días de Gemini (ADR). Es la mayor superficie de código del inventario. **Riesgos:**
la paridad de funciones de contexto sin Dynatrace **no está verificada**. Koney (AGPL-3.0) y Tetragon (Apache-2.0) siguen
como programas separados (decisión P9 de `decisions.md`, no la sección P9 de este plan), no se toca.

### P3. titanops, tlapix y db-sensor-operator: verificar y fijar valores por defecto

Casi todo ya cumple. El trabajo es **comprobarlo y que CI lo vigile**.

| Id | Tarea | Criterio de aceptación | Tamaño |
|---|---|---|---|
| P3.1 | titanops: confirmar que los sumideros de Splunk, Dynatrace y Datadog (`shared/titanops-export/backends.go`, `datadog.go`) siguen en `enabled: false` (`helm/titanops/values.yaml:223-230`) y que `cmd/titanops/main.go:560-565` solo los crea con `Enabled` | La prueba de arranque por defecto y `helm template` (P0.2, P0.3) pasan | S |
| P3.2 | titanops: `modules/ebeecontrol` (`dynatrace.go`, `config.go:19,93-99`, `agent.go`) sigue a P2 | Cerrado cuando P2.3 y P2.4 estén fusionados | S |
| P3.3 | titanops-ai: inferencia local por defecto. Gemini, Bedrock y Vertex (`shared/titanops-ai/backends.go:19-21`) siguen como stubs opcionales | Prueba: sin configuración, el proveedor es local | S |
| P3.4 | titanops: CockroachDB Serverless para la memoria de BrainOps (`infra/cockroachdb.tf`). Apagado por defecto (`enable_cockroachdb` en `infra/variables.tf:164-168`), pero `enable_brainops` lo requiere (`infra/variables.tf:158`) y los documentos de BrainOps se apoyan en él. Reemplazar por PostgreSQL o quitar el recurso | **Hecho en la PR que retira BrainOps (2026-12-31):** `infra/cockroachdb.tf`, `enable_brainops`, `enable_cockroachdb` y el proveedor `cockroach` se eliminaron; la decisión es I7 en `docs/decisions.md` y la nota está en `docs/brainops-retired.md`. Fila 22 del inventario cerrada. Licencia de CockroachDB (CockroachDB Software License) no es de código abierto aprobado | S a M (2 a 4 días, ADR). Depende de si BrainOps se construye |
| P3.5 | Auditar los valores por defecto del chart y de `infra/`: ninguna variable, Secret ni imagen de proveedor activos por defecto | Informe en la propia PR, con la salida de `helm template` | S |
| P3.6 | db-sensor-operator: confirmar que el sumidero por defecto es Prometheus y que Datadog solo funciona con `enabled` (`api/v1/databasesensor_types.go:109-158`, `internal/sink/datadog.go`) | Documentado y probado | S |
| P3.7 | tlapix y earthworm: sin dependencia propietaria en el código. Solo vigilar con P0 | Entran a la comprobación de independencia sin excepciones | S |

### P4. OllinAI: PRs abiertos y orden de fusión

Estado verificado al 2026-12-30: PR #7 y PR #8 abiertos. PR #9 abierto como **borrador** con OIDC de Vercel, y mantiene la
excepción `dynamodb:Scan`. #7 corrige la autenticación del colector y el cifrado de secretos de integración. #8 está apilado sobre #7 y desactiva las rutas stub (F1.3).

| Orden | PR | Qué hacer | Razón |
|---|---|---|---|
| 1 | #7 (autenticación del colector y cifrado de secretos de integración, `INTEGRATION_SECRET_ENCRYPTION_KEY`) | Fusionar primero, sin cambios de alcance | #8 está apilado sobre #7. No depende de Vercel |
| 2 | #8 (rutas stub desactivadas, F1.3 del plan de seguridad) | Fusionar tras #7, con una condición: añade manejo de `VERCEL_ENV` para ignorar la bandera `OLLINAI_ENABLE_STUB_ROUTES` en producción, un acoplamiento nuevo con Vercel. Pedir que use `NODE_ENV` solo, o una variable neutral, antes de fusionar | Cumple F1.3. Evita sumar acoplamiento con Vercel que P5.4 tendría que quitar |
| 3 | #9 (borrador, OIDC de Vercel) | **No fusionar tal cual.** Rehacer: identidad de carga de trabajo de Kubernetes en lugar de OIDC de Vercel | Choca con la regla I3. Ver P5.3 |

`INTEGRATION_SECRET_ENCRYPTION_KEY` (de #7) va en un Secret de Kubernetes: puede ser un `Secret` simple, o gestionado con
External Secrets Operator (Apache-2.0) si el clúster ya tiene un almacén. Se recomienda el `Secret` simple como mínimo y ESO
como mejora, porque ESO es una dependencia más.

### P5. OllinAI sin Vercel

Cubierto en gran parte por el [plan de migración](saas-aws-migration-plan.md) (decisión S2). Aquí se añade lo que exige ADR
0005. Estimación del ADR: 5 a 10 días.

| Id | Tarea | Criterio de aceptación | Tamaño |
|---|---|---|---|
| P5.1 | Contenedor con salida `standalone` de Next.js (`output: 'standalone'` en `next.config.js`), con imagen OCI y usuario sin root. Corre en Kubernetes o en cualquier host con contenedores | `docker run` levanta la app y `/api/health` responde sin variables de Vercel | M |
| P5.2 | Limitador de tasa: reemplazar `@vercel/kv` (`src/lib/middleware/rate-limit.ts:65,89-91`) por una interfaz con almacén compatible con Redis (Valkey o Redis según licencia, a verificar) y memoria como respaldo solo para una instancia | El límite funciona con 2 réplicas. La memoria local **no** sirve entre instancias sin estado | S a M |
| P5.3 | Reemplazar el OIDC de Vercel de #9 por identidad de carga de trabajo. Opciones neutrales: tokens proyectados de ServiceAccount de Kubernetes con OIDC federado, o SPIFFE/SPIRE (ADR 0004 ya usa identidades tipo SPIFFE). **IRSA y EKS Pod Identity son específicos de AWS**: son válidos solo como adaptador para el SaaS alojado en EKS, no como requisito del núcleo | Ninguna credencial de larga vida. Sin Vercel en la ruta de autenticación | M |
| P5.4 | Variables neutrales: `VERCEL_GIT_COMMIT_SHA` (`src/app/api/health/route.ts:11`), URL por defecto `https://ollin-ai.vercel.app` (`src/app/api/onboarding/snippet/route.ts:66`) y el literal `sourceIp: "vercel-serverless"` de `src/app/api/integrations/route.ts:189` pasan a leer variables propias (`APP_VERSION`, `PUBLIC_BASE_URL`) o a un valor neutral | Búsqueda de `vercel` en `src/` solo en documentación histórica | S |
| P5.5 | CI sin comentarios de vista previa de Vercel. Reemplazo: vista previa opcional como contenedor efímero, o ninguna. Reemplazar el `curl` fijo a `https://ollin-ai.vercel.app/api/webhooks/deployments` de `.github/workflows/ci.yml:71` por una URL configurable, igual que P2.6 | CI pasa sin token de Vercel | S |
| P5.6 | Borrar `.vercelignore`, `scripts/sync-vercel-env.sh` y `infra/terraform/vercel_iam.tf` (flujo de usuario IAM de Vercel). Reemplazar por la identidad de P5.3 | Sin archivo ni recurso de Vercel | S |
| P5.7 | Reescribir `docs/architecture-decisions/001-nextjs-vercel.md` como ADR superado | Documento marcado "Superseded" | S |

**Producción de Vercel durante la migración (decisión propuesta, no tomada):** Vercel sigue sirviendo producción hasta que
el despliegue en contenedor pase en un entorno de pruebas, con las mismas pruebas y la misma carga. La conmutación se hace por
DNS, con Vercel como respaldo, y se apaga solo después de un periodo sin tráfico a Vercel que el dueño fija. Mientras tanto,
Vercel es una **excepción registrada con fecha de vencimiento** (P0.5), no una dependencia aceptada. Esto cambia solo el
anfitrión. No decide la base de datos.

**Riesgos:** el rate limiter en memoria da falsos permisos con varias réplicas. Los Lambdas, SQS y EventBridge (filas 15 y 16)
siguen siendo de AWS y no se tocan aquí: se deciden tras la puerta de datos (ADR 0003 los permite como bordes de AWS detrás de
interfaz).

### P6. OllinAI: interfaz de repositorio (DynamoDB)

Es el **prerrequisito común** de cualquier opción de [la evaluación](dynamodb-evaluation.md) y no cambia el comportamiento.
Hechos verificados: 46 archivos de `src/` que no son pruebas (53 con las 7 pruebas dentro de `src/`) llaman a DynamoDB directamente, sin capa de repositorio. Hay 5 nombres en
`TableNames` y las tablas `attestations` y `ml` están en Terraform. Hay 4 índices secundarios y 3 `Scan` en el archivador de
retención. El disparador de streams está desactivado. El Terraform no define TTL, aunque `users.ts:239` escribe un TTL en la tabla `config` (token de restablecimiento).

| Id | Tarea | Criterio de aceptación | Tamaño |
|---|---|---|---|
| P6.1 | Inventario de patrones de acceso (consulta, tabla, índice, frecuencia, consistencia, transacción). Entrada de la puerta de decisión | Documento o script revisado. Parte de la sección 2.2 de la evaluación | S |
| P6.2 | Una interfaz por agregado. `withTenantScope` (`src/lib/dynamo/tenant-scope.ts`) deja de devolver entradas crudas de DynamoDB | Los 46 archivos de producción que llaman a DynamoDB usan la interfaz. DynamoDB es la única implementación | L (el grueso del trabajo; la evaluación no lo estima) |
| P6.3 | Suite de pruebas de conformidad contra la interfaz, sobre las 28 pruebas actuales de `tests/` | Pasa con DynamoDB. Reutilizable por otra implementación | M |
| P6.4 | Comprobar si la tabla `config` desplegada tiene TTL activo (ahí se guardan los tokens de restablecimiento) | Hecho confirmado por consulta a la tabla real | S |

**Riesgos:** los 46 archivos incluyen 6 Lambdas, así que el cambio cruza el servidor web y el procesamiento. La
estimación de P6.2 queda abierta hasta terminar P6.1.

### P8. Datos: decisión y migración (después de la puerta)

No se decide aquí. Recomendación de la evaluación (confianza alta en la interfaz, moderada en PostgreSQL por defecto, baja en
mantener un adaptador de DynamoDB):

| Paso | Contenido | Tamaño |
|---|---|---|
| P8.1 | Implementar PostgreSQL para un agregado de bajo riesgo (`audit`) con las mismas pruebas de conformidad | M |
| P8.2 | Prueba de concepto de unas 2 semanas: todos los agregados en PostgreSQL en pruebas, con RLS y una prueba de fuga entre inquilinos, más carga al volumen medido | M |
| P8.3 | **Puerta de decisión** ([evaluación, sección 8](dynamodb-evaluation.md)): retirar DynamoDB (B) o mantenerlo como adaptador del SaaS (A). Si ninguno, solo con excepción registrada y vencimiento | Decide el dueño |
| P8.4 | Cola y procesamiento (SQS, EventBridge, Lambda frente a NATS y trabajadores), solo después de la puerta | L |

Mientras no haya decisión, DynamoDB queda como **excepción registrada** con fecha de vencimiento, incluida la excepción de
`dynamodb:Scan` de #9 (pregunta 7 de la evaluación).

### P7. Comprobación bloqueante por repositorio

Cuando se cierran las filas del inventario de un repo, su comprobación pasa de informe a bloqueante. Orden sugerido según
filas cerradas: tlapix y earthworm (ya limpios), titanops, db-sensor-operator, quack (tras P1), ebeecontrol (tras P2),
OllinAI (tras P5 y con la excepción de DynamoDB vigente). Tamaño: S por repo.

### P9. Integraciones de Splunk y Dynatrace (después, sin prioridad)

| Id | Tarea | Tamaño |
|---|---|---|
| P9.1 | Mover `splunk-app/`, scripts de carga y el adaptador de Splunk a `integrations/splunk/` o a un repo propio, con README, pruebas contra un servidor simulado y su propia licencia (ver nota MIT "patos" y GPL de P1) | M |
| P9.2 | Mover enriquecedor, ingestión, cliente MCP y tablero de Dynatrace (`k8s/dynatrace/dashboard.json`) a un paquete o repo de integración | M |
| P9.3 | Documentar cada integración como opcional, con el aviso de que requiere un producto propietario de terceros | S |

Se hace **solo si** hay una demanda real de usuarios que ya tienen Splunk o Dynatrace. Los sumideros de titanops
(Splunk, Dynatrace, Datadog) ya son adaptadores opcionales y sostienen el ADR 0001.

---

## 4. Secuencia propuesta

| Etapa | PRs | En paralelo | Resultado verificable |
|---|---|---|---|
| 1 | P0.1 a P0.5 (informe sin bloquear), P1.1 a P1.4, P2.1, P3.1, P3.3, P3.5, P3.6, fusión de OllinAI #7 | Sí, repos distintos | Quack y el chart de ebeecontrol arrancan sin Splunk ni token de Dynatrace |
| 2 | P2.2 a P2.6, P4 (#8, rehacer #9), P5.1, P5.2, P6.1, P6.4 | Sí | ebeecontrol sin contexto de Dynatrace por defecto. OllinAI corre en contenedor |
| 3 | P5.3 a P5.7, P6.2, P6.3, P0.6, P3.4 | Parcial (P6.2 es el camino largo) | OllinAI sin Vercel. Repositorio detrás de interfaz. e2e con adaptadores apagados |
| 4 | P8.1 a P8.3, P7 por repo | Parcial | Puerta de decisión de DynamoDB. Comprobaciones bloqueantes |
| 5 | P8.4, P9 | Sí | Después. Sin prioridad |

Las etapas no son fechas. P6.2 y P8 dependen de datos que no tenemos (volumen, factura, patrones de acceso).

## 5. Riesgos transversales

| Riesgo | Mitigación |
|---|---|
| El cambio de OllinAI a contenedor y el cambio de datos coinciden y no se sabe cuál rompió algo | Se hacen en etapas distintas. P5 no toca la base de datos |
| La lista de denegación bloquea PRs por falsos positivos | Informativa primero, bloqueante por repo (P7) |
| Quitar Dynatrace baja la calidad del contexto y no se nota | Medir con el e2e de P0.6 y con casos de contexto antes y después. Hoy **no medido** |
| Una excepción que nunca se cierra | Fecha de vencimiento obligatoria y CI que falla (P0.5) |
| La estimación se queda corta (ADR: 25 a 40 días sin DynamoDB) | Es una estimación sin validar. Se revisa al terminar la etapa 1 |

## 6. Decisiones que necesito del dueño

1. ¿Se aprueba empezar ya P6 (interfaz de repositorio), sin esperar la puerta de datos?
2. ¿Se acepta la regla de Vercel durante la migración: excepción con vencimiento y conmutación por DNS (P5)?
3. Para #9: ¿rehacer con identidad de Kubernetes (P5.3) y mantener `dynamodb:Scan` hasta la puerta, con vencimiento?
4. Quack: ¿cómo se resuelve la mezcla MIT ("patos") y GPL del BPF antes de publicar bajo Apache 2.0?
5. ¿GitHub Actions queda fuera de la regla? (Recomendación: sí, es la plataforma de desarrollo.)
6. ¿Hay demanda real que justifique empezar P9?
7. Las seis decisiones de DynamoDB están en la [evaluación, sección 9](dynamodb-evaluation.md).
