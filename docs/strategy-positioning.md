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
| **Teardown en un clúster de pruebas** | Instalar Tetragon + Koney (y Falco si se quiere) y compararlos con eBeeControl en el mismo escenario: ¿qué falta para llegar de la alerta a una contención segura y auditada? | Si Koney + Tetragon + un runbook ya cubren L3 con aprobación, nuestra capa tiene poco valor. Si no, medimos la distancia |
| **Teardown de AI SRE** | Probar Komodor (o su versión de prueba) y un agente OSS sobre el mismo incidente. ¿Ejecutan con aprobación, reversa y auditoría, o solo investigan? | Confirma o descarta la hipótesis de la escalera |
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
