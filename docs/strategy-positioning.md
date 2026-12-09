# Estrategia y posicionamiento frente al mercado de observabilidad de Kubernetes

Fecha: 2026-12-08. Estado: **propuesta para decidir**. Está en español. Lo que no esté respaldado por una fuente o
por el código lo marco como **Hipótesis**. Etiquetas de estado como en [STATUS.md](STATUS.md).

Este documento responde dos preguntas: ¿tenemos una estrategia sólida?, y ¿cómo nos posicionamos entre los
productos que monitorean y observan Kubernetes, propietarios y de código abierto?

## 1. Veredicto honesto

**La tesis es plausible, pero hoy no es sólida.** Hay tres razones, y una es una corrección a lo que dije antes.

1. **El mercado ya hace RCA con IA sobre Kubernetes.** Datadog, Dynatrace, Komodor y Metoro lo ofrecen, y varios
   agentes de código abierto también. Competir con "otro RCA con IA" no tiene sentido.
2. **El diferenciador que propuse para la cuña, el engaño, ya existe como proyecto de código abierto.**
   [Koney](https://github.com/dynatrace-oss/koney) (Dynatrace, AGPL-3.0, 99 estrellas, actividad hasta 2026-11-26)
   planta honeytokens, los vigila con Tetragon y reenvía las alertas. Hay otros: Tracebit (comercial) y
   `cloudleaf-k8s` (nuevo, sin adopción todavía). **Cuando presenté la opción A como "diferenciador claro" no había
   investigado esto.** El propio repo de eBeeControl ya lo menciona en `docs/KONEY-INTEGRATION.md`: "eBeeControl es
   la capa de inteligencia sobre Koney". El diferenciador real de eBeeControl no es plantar señuelos. Es lo que
   viene después.
3. **No hay una prueba de punta a punta** de nada de esto en un clúster real (ver STATUS).

Lo que sí se sostiene: una **capa de respuesta segura**, neutral respecto al proveedor y con evidencia auditable.
Sección 4.

## 2. El mercado, según lo que pude verificar

| Categoría | Ejemplos | Qué hacen | Qué implica para nosotros |
|---|---|---|---|
| **Suites propietarias con IA** | Datadog (Bits AI SRE, [GPU Monitoring con página de inferencia](https://docs.datadoghq.com/gpu_monitoring/inference)), Dynatrace (Davis) | Investigan incidentes sobre la telemetría que recolectan. Datadog cobra por investigación según una [comparación de Metoro](https://metoro.io/blog/best-observability-tools-with-ai). Davis lleva años haciendo análisis causal en empresas grandes | Compiten en RCA y ya entraron en cargas de IA. No ganamos por tener "IA" |
| **AI SRE para Kubernetes** | [Komodor](https://komodor.com/learn/what-is-ai-sre/), Metoro (eBPF más RCA con IA), agentes de código abierto | Investigan fallas de Kubernetes y proponen o aplican arreglos | Es el competidor más cercano en "causa raíz". Komodor publica incluso [comparaciones con agentes OSS](https://komodor.com/blog/komodor-ai-sre-vs-oss-ai-agent-a-technical-comparison-of-agentic-ai-for-kubernetes-troubleshooting/) |
| **Observabilidad eBPF** | Coroot (OSS), Pixie, Hubble (red L3/L4), groundcover (en tu propia VPC, precio por nodo), Odigos, Beyla, Parca | Telemetría de aplicación sin instrumentar código | La telemetría genérica con eBPF se está **estandarizando**: OpenTelemetry eBPF Instrumentation (OBI) está en beta desde KubeCon EU 2026, con licencia Apache 2.0 y salida OTLP ([resumen](https://dev.to/x4nent/opentelemetry-ebpf-instrumentation-obi-the-complete-guide-kubecon-eu-2026-beta-launch-5e2o)). No es un foso |
| **Seguridad en tiempo de ejecución y engaño** | [Tetragon](https://github.com/cilium/tetragon) (Apache-2.0, 5.2 mil estrellas, activo), Koney, Tracebit | Detectan accesos y aplican políticas con eBPF. Koney automatiza señuelos | Tetragon y Koney son la **base** sobre la que construir, no los rivales a reemplazar |
| **Cargas de IA y "shadow AI"** | Datadog GPU Monitoring, Nirmata (descubrimiento de shadow AI), ARMO (descubrimiento de cargas de IA), groundcover | Inventario de cargas de IA, uso de GPU, tráfico hacia APIs de LLM | Los incumbentes ya cubren la **métrica**. Queda abierto lo causal y la acción (ver la propuesta del módulo de IA) |

No investigué a fondo Falco, Sysdig ni las herramientas de costos (por ejemplo OpenCost). Falta esa pasada antes de
afirmar nada sobre ellos.

## 3. Qué pieza del portafolio se diferencia y cuál no

Evaluación honesta, con la evidencia que tengo. "Por demostrar" significa que la diferencia es plausible pero no hay
medición.

| Pieza | Diferenciación | Por qué |
|---|---|---|
| **Capa de acción segura** (guardas, aprobación, reversa, auditoría, evidencia) | **Por demostrar, la más prometedora** | Ningún competidor revisado la presenta como su centro. Hipótesis a probar con el teardown de la sección 6. Es lo que ya construimos con más rigor (modo observe, "omitido no es éxito", pruebas de mutación) |
| **eBeeControl** | Media si se construye sobre Koney y Tetragon. Baja si reimplementa el despliegue de señuelos | La parte única es respuesta y contención con aprobación. La licencia AGPL de Koney obliga a integrar por CRDs y no copiar su código |
| **Quack** (sched_ext) | **Alta, nicho** | Un scheduler en el kernel guiado por prioridad es técnicamente distinto. La medición la reportó el autor y falta que la actuación llegue al scheduler. Se conecta con las cargas de IA (sección 5) |
| **OllinAI** (cambios) | Baja como producto aislado, útil como contexto | Riesgo de despliegue y DORA es un espacio concurrido. Alimenta el RCA con "qué cambió" |
| **Earthworm** (salud) | Por demostrar | La salud de nodos está bien cubierta por herramientas estándar. La ventaja de la detección temprana con eBPF no está medida |
| **Tlapix** (certificados) | Baja a media | cert-manager cubre la renovación. El descubrimiento de certificados "sombra" es la idea distinta, pero TLS 1.3 cifra el certificado y el módulo hoy no lo ve (ver STATUS) |

## 4. Dónde sí hay espacio (Hipótesis)

### Una frase de posicionamiento

> **La capa de acción segura para Kubernetes.** Detecta con eBPF (el nuestro o el tuyo: Tetragon, Koney), explica
> con evidencia, y solo actúa si las guardas lo permiten, sobre cualquier stack de observabilidad.

No decimos "mejor RCA". Decimos qué pasa **después** del diagnóstico.

### La escalera de autonomía

| Nivel | Qué hace el sistema | Quién decide |
|---|---|---|
| L0 Observa | Recolecta y exporta señales | Persona |
| L1 Explica | Correlaciona y presenta evidencia | Persona |
| L2 Propone | Arma un plan con evidencia y riesgo | Persona aprueba |
| L3 Actúa con aprobación | Ejecuta con reversa tras una aprobación explícita | Persona aprueba, sistema ejecuta |
| L4 Actúa dentro de límites | Ejecuta solo acciones reversibles, de bajo impacto, dentro de un radio acotado, con auditoría | Política |

Hipótesis: los productos de IA revisados se concentran en L1 y L2, y la confianza para L3 y L4 es lo que frena la
adopción. Hay que comprobarlo: la sección 6 propone cómo. Hoy eBeeControl llega a L2 (propone) y, en modo `enforce`, ejecuta con guardas pero **sin
aprobación**: no existe L3. Las aprobaciones y los límites de radio de impacto son ⚪ Planeado (hito M5 del plan de la cuña).

### Tres apoyos del posicionamiento

1. **Neutral:** no reemplaza el stack del cliente, se monta encima (ADR 0001).
2. **Datos locales:** la acción se decide en el clúster. Lo que sale a la SaaS es lo que el cliente decida enviar.
3. **Evidencia auditable:** cada acción trae qué se vio, qué se decidió, quién aprobó y qué se hizo.

## 5. Cambios de estrategia que propongo

1. **eBeeControl se construye sobre Koney y Tetragon.** El hito M2 del plan de la cuña (montar el señuelo) se
   reemplaza por "aplicar una `DeceptionPolicy` de Koney". Se elimina el despliegue propio de señuelos cuando Koney lo
   cubra. Ahorra trabajo y reduce riesgo. Condición: integrar por CRDs, por la licencia AGPL.
2. **Portafolio por prioridad:**
   - **Núcleo:** capa de acción segura + eBeeControl (respuesta) + Quack.
   - **Vertical nuevo:** cargas de IA en Kubernetes (propuesta en `docs/proposals/ai-workloads-module.md`).
   - **Proveedores de contexto:** OllinAI y Earthworm alimentan el RCA y no se venden por separado.
   - **A revisar:** Tlapix. Es la pieza más débil frente a cert-manager y el límite de TLS 1.3.
   Esto es una propuesta tuya para decidir, no una conclusión.
3. **Mensaje:** no hablar de "RCA con IA". Hablar de acción segura, evidencia y neutralidad.
4. **El pitch cambia de cuña a cuña:** la lámina de diferenciador deja de decir "engaño" y dice "respuesta segura sobre
   señales de alta precisión". Falta actualizar `pitch-35000-pies.md` y `pitch-35000-feet.md` cuando decidas.

## 6. Cómo comprobar si la estrategia es sólida (2 a 4 semanas)

| Prueba | Qué hace | Criterio de decisión |
|---|---|---|
| **Comparativa práctica (teardown) en un clúster de pruebas** | Instalar Tetragon + Koney (y Falco si se quiere) y compararlos con eBeeControl en el mismo escenario: ¿qué falta para llegar de la alerta a una contención segura y auditada? | Si Koney + Tetragon + un runbook ya cubren L3 con aprobación, nuestra capa tiene poco valor. Si no, medimos la distancia |
| **Comparativa práctica (teardown) de AI SRE** | Probar Komodor (o su versión de prueba) y un agente OSS sobre el mismo incidente. ¿Ejecutan con aprobación, reversa y auditoría, o solo investigan? | Confirma o descarta la hipótesis de la escalera |
| **10 a 15 entrevistas** | Con equipos de plataforma y seguridad: qué los frena para activar acciones automáticas, qué pagarían, qué ya tienen | Si nadie nombra la confianza en la acción como freno, la tesis se debilita |
| **Una corrida de punta a punta** | El plan `WEDGE-E2E` (ebeecontrol PR #3), ajustado por el cambio de M2 | Criterios ya fijados en ese plan |

**Criterio de abandono propuesto:** si tras los dos teardowns y las entrevistas el valor de la capa de acción segura
no se distingue de lo que ya existe, se replantea el posicionamiento antes de reescribir código.

## 7. Orden de trabajo propuesto

1. Estrategia primero (este documento y la sección 6).
2. Después, el plan técnico (ADR 0003 y su plan de migración).
3. Después, las reescrituras que la estrategia justifique. Candidatos, sin decidir: eBeeControl de TypeScript a Go,
   el backend de OllinAI de TypeScript a Go, Tlapix y el agente de OllinAI de Rust a Go. Ninguna se hace antes de
   que la sección 6 dé resultado.

## 8. Riesgos

| Riesgo | Mitigación |
|---|---|
| Los incumbentes ya cubren L3 y L4 mejor de lo que supongo | Los teardowns de la sección 6 antes de invertir |
| La licencia AGPL de Koney contamina el producto | Integrar solo por CRDs, sin código compartido. Decidir la licencia propia antes del lanzamiento |
| Los incumbentes entran en cargas de IA más rápido de lo que llegamos | Enfocarse en lo causal y en la acción, no en métricas |
| Dispersión del equipo | Portafolio por prioridad (sección 5) |
| Evidencia insuficiente para inversionistas | Una corrida de punta a punta antes del pitch |

## 9. Diferenciación: análisis a fondo

Dirección del dueño del proyecto (2026-12-08): **no pelear la guerra del RCA**. La diferencia está en Koney, eBPF,
CDC con Lactifluus y Debezium, agentes de IA y un precio mucho menor que el de Datadog.

| Diferenciador | ¿Es exclusivo nuestro? | Evidencia | Veredicto | Qué lo haría defendible |
|---|---|---|---|---|
| **Koney** | No. Es un proyecto de Dynatrace (AGPL-3.0) | Reenvía sus alertas de forma nativa a Dynatrace | Es un **componente**, no un foso. Pero su integración nativa es con un solo proveedor | "Koney sin Dynatrace": respuesta y salidas neutrales sobre sus señales. Es una hipótesis a comprobar |
| **eBPF** | No. Se está estandarizando | OpenTelemetry eBPF Instrumentation, Tetragon, Coroot, Pixie | Ya no diferencia por sí solo | Señales que otros no usan (sched_ext, señuelos, TLS) y **correlacionadas** entre sí |
| **CDC con Lactifluus + Debezium** | Parece la pieza más inusual del portafolio | **No investigué el panorama de CDC en Kubernetes** (la herramienta de búsqueda no estaba disponible en esta pasada) | **Por investigar.** Prometedora, sin respaldo todavía | Cambios de datos correlacionados con despliegues y señales de kernel. Hoy Lactifluus solo cubre PostgreSQL y no emite eventos neutrales a titanops |
| **Agentes de IA** | No. Todos los competidores los tienen | Datadog, Komodor, Metoro, agentes OSS | No diferencia | Que sean de código abierto, con **modelo propio o local** (los datos no salen del clúster) y **acotados por guardas y aprobación**. Falta definir qué tareas hacen |
| **Precio** | No. groundcover (precio por nodo), Coroot y otros también compiten por costo | Comparativas de Metoro y groundcover | **No es un foso.** "Más barato que Datadog" se copia | Costo marginal bajo por diseño (Apache-2.0, autohospedable, eBPF sin ingesta por GB) y un modelo de precios claro. Necesita números |

Una limitación importante del CDC: **solo ve escrituras** (lee el registro de transacciones). No ve `SELECT`. Un señuelo
en una base de datos solo detectaría que alguien lo **modifica o borra**, no que lo **lee**.

### Lectura honesta

Ninguna de las cinco cosas, por sí sola, es un foso. Lo que puede serlo es la **combinación y cómo se entrega**:

> Señales de alta precisión (señuelos, kernel, cambios de datos) **correlacionadas** entre sí y con los cambios de
> despliegue, con respuesta **aprobada por una persona**, en código abierto (Apache-2.0), neutral respecto al proveedor
> y a una fracción del costo.

Es una hipótesis, no un hecho. Se comprueba con la comparativa práctica y las entrevistas (sección 6), y con números de
costo que hoy no tenemos.

Preguntas que necesito para afinarlo:
1. ¿Qué tareas concretas harían los **agentes de IA**? (investigar, redactar políticas, proponer acciones, explicar). Cada una compite en un lugar distinto.
2. ¿Qué número de precio tienes en mente (por nodo, por clúster, gratis + soporte)?
3. ¿Hay clientes o contactos con bases de datos en Kubernetes que quieran probar Lactifluus?

## 10. ¿Más de una cuña?

Sí se puede, con condiciones. Una cuña es una apuesta con un comprador, un valor en días y una prueba medible.
Más de una divide un equipo pequeño. Una regla práctica: **una cuña principal y una exploración acotada.**

| Cuña | Comprador | Piezas | Estado de la evidencia | Esfuerzo hasta una prueba |
|---|---|---|---|---|
| **W1. Engaño + respuesta segura** | Seguridad y plataforma | eBeeControl, Koney, Tetragon | Plan listo (`WEDGE-E2E`). Competidores identificados | Medio. Mucho ya está definido |
| **W2. Cambios de datos en Kubernetes** | Plataforma y datos | Lactifluus, Debezium, contexto de OllinAI | **Panorama no investigado** | Medio. Lactifluus existe. Falta un evento neutral y una prueba con una base de datos real |
| **W3. Cargas de IA** | Plataforma de ML | Quack, eBPF, GPU | Competidores fuertes en métricas. Hueco causal por comprobar | Alto: nodos con GPU y alto costo |

**Propuesta:**
- **W1 es la principal.** Es la que tiene plan, comprador claro y no depende de hardware caro.
- **W2 como exploración con tiempo limitado** (dos semanas): investigar el panorama, correr Lactifluus sobre un PostgreSQL real
  en un clúster de pruebas, emitir un evento neutral y hacer 5 entrevistas. Al final se decide: promoverla, pausarla o descartarla.
- **W3 queda después** de que W1 tenga su primera prueba (ver `docs/proposals/ai-workloads-module.md`).
- Las cuñas comparten la **plataforma** (eventos, aprobaciones, auditoría, guardas), así que el trabajo de la capa de acción
  segura sirve a todas. Eso reduce el costo de tener más de una.
- **Regla de parada:** si W2 consume más de una cuarta parte del esfuerzo antes de su decisión, se pausa.

## 11. Glosario

**Teardown (comparativa práctica).** Viene del mundo del hardware: desarmar un producto de la competencia para ver cómo está
hecho. Aquí significa **instalar el producto competidor, correr el mismo escenario que el nuestro y anotar qué hace y qué no**.
Es una prueba de mercado, no la acción de apagar infraestructura (en ese sentido de "tear down" no se usa aquí).

## 12. eBeeControl hoy: L2, "enforce" y qué falta para L3

**Resumen:** el modo por defecto (`dry-run`) es L2, propone y registra. El modo `enforce` ejecuta **sin que una persona
intervenga**, y no existe una reversa. Eso es más autonomía de la que mi escalera permite en L4.

### Qué pasa hoy, paso a paso

1. Llega un evento de acceso a un señuelo.
2. Se clasifica (`low` a `critical`) con el contexto del pod. Si el contexto falta o está viejo, se retiene el aislamiento (PR #1 y #2).
3. El planificador arma un plan: en `high` y `critical`, aislar el pod y bloquear su entrada, más más señuelos.
4. El ejecutor recorre el plan **por prioridad y ejecuta cada acción sin esperar a nadie** (`executeResponse`, con hasta 3 reintentos).
5. Antes de cada acción, la guarda decide si se permite:

| Control | Existe |
|---|---|
| Modo `dry-run` por defecto, `enforce` explícito | Sí |
| Namespaces protegidos (`kube-system`, etc.) | Sí |
| Validación de nombres de pod y namespace | Sí |
| Enfriamiento (15 min por pod y acción) y tope de 10 acciones por hora | Sí, en memoria: un reinicio los borra |
| Aislamiento solo del pod que tocó el señuelo (etiqueta + NetworkPolicy) | Sí (PR #1) |
| Contexto ausente o viejo retiene el aislamiento | Sí (PR #2) |
| **Una persona aprueba antes de actuar** | **No** |
| **Caducidad de una propuesta no aprobada** | **No** |
| **Reversa (`undo`)** | **No** (no hay código de deshacer) |
| Vista previa del radio de impacto | No |

### Qué significa cada nivel en la práctica

| Nivel | Qué ocurre | eBeeControl |
|---|---|---|
| **L2, propone** | Genera el plan y lo registra. No toca el clúster | `dry-run` (por defecto) |
| **L3, actúa con aprobación** | El plan queda **pendiente**. Una persona identificada lo aprueba o lo rechaza. Si nadie responde, caduca y no se ejecuta. Se aplica, se audita y se puede deshacer | **No existe** |
| **L4, actúa dentro de límites** | Ejecuta solo acciones reversibles y de bajo impacto, dentro de un radio acotado, con auditoría | `enforce` se parece, pero **sin reversa**, así que no cumple |

### Por qué importa

Un falso positivo es creíble: un administrador que entra con `kubectl exec` y lee el archivo señuelo, o un respaldo que recorre
el sistema de archivos. En `enforce`, hoy eso **aísla un pod de producción sin que nadie lo vea antes**. Las guardas
reducen el daño (un solo pod, tope por hora, namespaces protegidos), pero no lo evitan.

### Qué hay que construir para L3

(En el plan, frente F4 de `docs/plan-security-wiring-apis.md`.)

1. Estado **propuesta pendiente** en lugar de ejecutar de inmediato.
2. Aprobación con **identidad real** (OIDC o los tokens del gateway) y registro de quién aprobó.
3. **Caducidad** (por ejemplo, 15 minutos).
4. **Notificación** de la propuesta (webhook firmado).
5. **Vista previa del radio de impacto.**
6. **Undo** probado.
7. Una sola implementación de la guarda (hoy hay tres).

## 13. AGPL y Koney: qué obliga y qué no

**La licencia de Koney es AGPL-3.0.** Nuestro código será Apache-2.0. Son compatibles si los mantenemos como **programas
separados**. Esto no es asesoría legal: antes del lanzamiento conviene que lo revise un abogado.

### Qué es la AGPL

Es una licencia de copyleft fuerte. Dos reglas importan:
1. Si **combinas** código AGPL con el tuyo en un mismo programa y lo distribuyes, **todo el conjunto** debe ser AGPL.
2. Si **modificas** un programa AGPL y lo ofreces como servicio por red, debes **publicar tus modificaciones** (la cláusula
   de red, la diferencia con la GPL normal).

### Qué es "integrar solo por CRDs"

Koney corre en el clúster como un operador. Nosotros **creamos recursos de Kubernetes** (`DeceptionPolicy`) y Koney reacciona.
Es un programa distinto que se comunica con el nuestro por la API de Kubernetes, es decir, **datos**, no código enlazado.
En general eso **no crea una obra derivada**, y nuestro código sigue siendo Apache-2.0.

| Hacer esto está bien | Hacer esto nos obligaría a AGPL |
|---|---|
| Crear y leer `DeceptionPolicy` con un cliente dinámico de Kubernetes y estructuras que escribimos nosotros | **Copiar** código de Koney a nuestro repositorio |
| Pedir al usuario que instale Koney desde su repositorio (chart upstream) | **Importar** sus paquetes Go (por ejemplo sus tipos de API) para que se compilen dentro de nuestro binario |
| Documentar los campos de la política que usamos | **Modificar** Koney y ofrecerlo como servicio sin publicar los cambios |
| | Copiar sus esquemas de CRD o su chart dentro de nuestro paquete como si fueran nuestros |

Para el SaaS: si solo usamos Koney sin modificar, dentro del clúster del cliente, no hay obligación de publicar nada nuestro.
Si lo distribuimos nosotros (empaquetado en nuestro chart o nuestra imagen), cumplimos la AGPL **para ese componente**
(licencia, aviso y acceso al código fuente de Koney), y sigue siendo un componente separado. La opción más sencilla es **no
redistribuirlo**.

### "Ahorra trabajo": a qué me refería

El hito M2 del plan de la cuña era: *"el despliegue monta el Secret señuelo como archivo donde Tetragon lo vigila"*, es decir,
escribir y probar nuestro propio código de colocación, rotación y limpieza de señuelos. Koney **ya hace eso** y genera la
política de Tetragon que lo vigila. Con Koney, M2 pasa a ser *"aplicar una `DeceptionPolicy`"*, que es una tarea mucho más
corta. Nos queda la parte que Koney no hace: **respuesta, aprobación, evidencia y salidas neutrales**.

Se pierde algo: dependemos del proyecto de Dynatrace (su calendario, su diseño, su licencia), y sus alertas están hechas
para Dynatrace. Nosotros consumiríamos los eventos de Tetragon directamente.

## Fuentes

Tetragon, Koney y `cloudleaf-k8s`: datos de la API de GitHub (estrellas, licencia, último push) al 2026-12-08.
[Datadog GPU Monitoring](https://docs.datadoghq.com/gpu_monitoring/inference) ·
[Datadog Bits AI SRE](https://www.datadoghq.com/blog/building-bits-ai-sre/) ·
[Komodor AI SRE](https://komodor.com/learn/what-is-ai-sre/) ·
[Komodor frente a agentes OSS](https://komodor.com/blog/komodor-ai-sre-vs-oss-ai-agent-a-technical-comparison-of-agentic-ai-for-kubernetes-troubleshooting/) ·
[Metoro, herramientas de observabilidad con IA](https://metoro.io/blog/best-observability-tools-with-ai) ·
[Metoro, herramientas eBPF](https://metoro.io/blog/top-ebpf-observability-tools) ·
[OpenTelemetry eBPF Instrumentation](https://dev.to/x4nent/opentelemetry-ebpf-instrumentation-obi-the-complete-guide-kubecon-eu-2026-beta-launch-5e2o) ·
[Koney (Dynatrace)](https://www.dynatrace.com/news/blog/cyber-deception-with-koney-and-dynatrace/) ·
[Nirmata, shadow AI](https://nirmata.com/2026/11/16/how-to-detect-shadow-ai/) ·
[ARMO, descubrimiento de cargas de IA](https://www.armosec.io/blog/ai-workload-discovery/).
Varias de estas fuentes son blogs de proveedores o de comparación. Sus afirmaciones sobre competidores no están
verificadas de forma independiente.
