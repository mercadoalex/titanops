# TitanOps a 35,000 pies

Documento para alinear estrategia y preparar el pitch a inversionistas. Está escrito en español.
Versión en inglés: [pitch-35000-feet.md](pitch-35000-feet.md). Mantener las dos sincronizadas.
Las etiquetas de estado siguen [STATUS.md](STATUS.md): 🟢 Medido · 🟡 Construido · ⚪ Planeado.
Todo lo que sea hipótesis de mercado o de negocio está marcado como **Hipótesis**. Nada de eso está validado todavía.

Última revisión: 2026-12-08.

---

## 1. La idea en una frase

> Las plataformas de observabilidad te dicen **qué** pasó, y con IA a veces **por qué**, usando la telemetría que ya recolectaron.
> TitanOps ve las causas que esa telemetría no ve (kernel, certificados, scheduler, accesos a señuelos, cambios de despliegue) y **actúa con salvaguardas y evidencia auditable**, sobre cualquier backend de observabilidad.

TitanOps es **un solo producto modular**, no un catálogo de proyectos. El repo `titanops` es el integrador y hace trabajo real (kernel de módulos, motor de correlación, gateway `/v1` con autenticación, canal de agentes con mTLS, dashboard, exportaciones). Los módulos (Tlapix, Quack, Earthworm, eBeeControl, OllinAI, db-sensor-operator) se desarrollan en sus propios repos y pueden trabajar solos, pero se complementan: el valor agregado está en la combinación. Hoy la mayor parte de ese valor combinado sigue ⚪ Planeada o 🟡 Construida sin medir.

Tres pilares:

| Pilar | Qué significa | Estado hoy |
|---|---|---|
| **1. Señales que nadie más ve** | eBPF y datos de cambio dan causas con evidencia, no solo correlación estadística | 🟡 La mayoría de los sensores existen como código; 🟢 solo el scheduler de Quack tiene una medición (reportada por el autor) |
| **2. Acción segura** | Observar por defecto, aprobar antes de actuar, auditar todo, "omitido" nunca se reporta como éxito | 🟡 Guardas y modo observe/enforce construidos en titanops y eBeeControl; el ejecutor autónomo real sigue ⚪ |
| **3. Neutral y local** | Se monta sobre Dynatrace, Datadog, Splunk, Prometheus u otros; los datos se quedan en el clúster | 🟡 Interfaces y exportadores construidos; ⚪ ninguno probado contra un proveedor real |

### Alcance: Kubernetes

TitanOps es **solo para Kubernetes**. Se construye, se prueba y se da soporte únicamente para clústeres de
Kubernetes, y esa es la especialidad. Otros entornos (VMs sueltas, ECS, Nomad, serverless) quedan fuera.
El detalle, la matriz de soporte y las decisiones abiertas están en [ADR 0002](adr/0002-kubernetes-scope.md) (propuesto).

---

## 2. Vista a 35,000 pies

```mermaid
flowchart LR
  subgraph IN["ENTRADAS"]
    direction TB
    K8S["API de Kubernetes<br/>nodos, pods, leases, eventos"]
    KRN["Kernel (eBPF)<br/>heartbeats, TLS, scheduler"]
    TET["Tetragon<br/>accesos a archivos y procesos"]
    CICD["CI/CD y despliegues<br/>webhooks de cambio, incidentes"]
    DB["Bases de datos<br/>cambios CDC (Lactifluus)"]
    VEN["Telemetría existente<br/>Prometheus, Dynatrace, Datadog, Splunk"]
  end

  subgraph MOD["MÓDULOS (cada uno en su repo)"]
    direction TB
    EW["🪱 Earthworm<br/>salud del clúster"]
    TL["🦡 Tlapix<br/>ciclo de vida de certificados"]
    EB["🐝 eBeeControl<br/>engaño y detección de amenazas"]
    QK["🦆 Quack<br/>scheduling de CPU"]
    OL["🔮 OllinAI<br/>inteligencia de cambios"]
  end

  subgraph PLAT["PLATAFORMA (titanops)"]
    direction TB
    BUS["Eventos neutrales<br/>CloudEvents / protobuf"]
    COR["Correlación<br/>agrupa señales en incidentes"]
    ENR["Enriquecimiento<br/>criticidad, dueño, calidad del dato"]
    DEC["Decisión<br/>reglas hoy, modelos locales después"]
    GRD["Guardas y aprobación<br/>observe, enforce, auditoría"]
    GW["Gateway + Dashboard<br/>en el clúster, con autenticación"]
  end

  subgraph OUT["SALIDAS"]
    direction TB
    ACT["Acciones en el clúster<br/>aislar pod, cordon, renovar cert, priorizar CPU"]
    EXP["Exportación<br/>OTLP, Prometheus, webhook firmado,<br/>Datadog, Splunk, Dynatrace"]
    HUM["Personas<br/>aprobaciones, reportes forenses,<br/>vista multi-clúster (OllinAI, después)"]
  end

  K8S --> EW
  KRN --> EW
  KRN --> TL
  KRN --> QK
  TET --> EB
  CICD --> OL
  DB -.->|"integración por eventos"| BUS
  VEN -->|"Source"| ENR

  EW --> BUS
  TL --> BUS
  EB --> BUS
  QK --> BUS
  OL --> BUS

  BUS --> COR --> DEC --> GRD
  ENR --> DEC
  COR --> GW
  GRD --> GW

  GRD -->|"solo si está permitido"| ACT
  GRD --> EXP
  GW --> HUM
  COR --> EXP
```

Cómo leerlo:

- **Izquierda:** las entradas. Algunas ya las tiene el cliente (telemetría), otras son nuestras (eBPF, Tetragon, cambios).
- **Centro:** cada módulo es independiente y publica eventos con un esquema común. La plataforma los correlaciona, los enriquece, decide y pasa todo por las guardas.
- **Derecha:** una acción nunca sale directo del modelo. Pasa por las guardas (observar por defecto, aprobación, límites, auditoría). Los exportadores llevan lo mismo a las herramientas que el cliente ya usa.

---

## 3. Qué hace cada pieza

| Pieza | Función | Entradas | Salidas | Estado hoy |
|---|---|---|---|---|
| 🪱 **Earthworm** (salud) | Detecta nodos o componentes enfermos antes de que fallen, y propone remediación | Leases y latidos de K8s, sondas eBPF | Anomalías, propuestas de cordon o reinicio | 🟡 Corre con datos simulados. Las sondas eBPF (C) existen pero no se cargan. La remediación está construida con guardas (observe por defecto) pero no funciona dentro del binario de la plataforma |
| 🦡 **Tlapix** (certificados) | Descubre certificados, incluidos los "sombra" que nadie administra, predice vencimientos y renueva | Handshakes TLS (eBPF), inventario K8s | Alertas de expiración, renovación ACME | 🟡 Reglas y predicción (basada en reglas) con pruebas. ⚪ Renovación ACME completa, daemon conectado, inventario. No ve certificados TLS 1.3 (van cifrados) |
| 🐝 **eBeeControl** (amenazas) | Siembra señuelos (honeytokens) y reacciona cuando alguien los toca | Eventos de Tetragon, contexto del pod | Clasificación, plan de respuesta, reporte forense | 🟡 Clasificador y planificador con pruebas; aísla el pod correcto y no actúa por defecto. ⚪ Stream real de Tetragon (hoy simulado), montaje de señuelos donde Tetragon mira |
| 🦆 **Quack** (rendimiento) | Reparte CPU entre contenedores con un scheduler en el kernel (sched_ext) según prioridad | Métricas de contención, prioridades | Prioridades por cgroup | 🟢 Mejora de prioridad bajo contención, reportada por el autor en EKS con kernel propio (Linux 6.12+). ⚪ La decisión de IA aún no llega al scheduler |
| 🔮 **OllinAI** (cambios) | Puntúa el riesgo de cada despliegue, mide DORA, correlaciona cambios con incidentes | Webhooks de CI/CD e incidentes | Riesgo por cambio, métricas, vista de equipo | 🟡 Ingesta y puntaje construidos (app web en AWS). En revisión: autenticación HMAC del colector y cifrado de secretos (PR #7). ⚪ Adaptador a la plataforma, PagerDuty/GitHub nativos, SSO |
| 🗄️ **Lactifluus** (bases de datos) | Observa cambios en bases de datos (CDC) y alerta sobre anomalías | Eventos Debezium | Métricas, alertas, dashboard | 🟡 Hermano de la familia, no parte de la plataforma. Los endpoints ya exigen autenticación (PR #34) |
| ⚙️ **Plataforma** | Contrato de módulos, correlación, enriquecimiento, guardas, gateway, exportación | Eventos de los módulos y fuentes externas | Incidentes, acciones permitidas, datos exportados | 🟡 Contrato, correlación (⚪ aún sin alimentar), gateway con autenticación, exportadores con HTTP real, firmas, interfaces Source/Enricher. ⚪ Ejecutor de acciones, bus NATS, modelos ONNX |

---

## 4. Un caso de punta a punta

El caso que mejor muestra el diferenciador: un acceso a un señuelo se vuelve un incidente con contexto, una propuesta de acción y una aprobación humana.

```mermaid
sequenceDiagram
  autonumber
  participant Atk as Proceso en un pod
  participant Tet as Tetragon (eBPF)
  participant EB as eBeeControl
  participant ENR as Enriquecimiento
  participant OL as OllinAI
  participant G as Guardas y aprobación
  participant P as Persona (dashboard)
  participant K as Clúster
  participant X as Herramientas del cliente

  Atk->>Tet: lee el secreto señuelo
  Tet->>EB: evento de acceso al señuelo
  EB->>ENR: ¿qué pod es, qué tan crítico?
  ENR-->>EB: contexto (presente, viejo o ausente)
  EB->>OL: ¿hubo un despliegue reciente de ese servicio?
  OL-->>EB: cambio y riesgo asociado
  EB->>G: propone aislar el pod (con evidencia)
  alt contexto ausente o viejo
    G-->>P: acción retenida, decide una persona
  else contexto presente y modo enforce
    G->>P: pide aprobación
    P->>G: aprueba
    G->>K: aplica NetworkPolicy al pod correcto
  end
  G->>X: evento firmado (CloudEvents) + auditoría
  Note over G,X: si la acción se omite, el registro dice "omitida", nunca "éxito"
```

Qué lo hace distinto de "otro detector con IA":

- Un acceso a un señuelo es una señal de **alta precisión**: nadie legítimo debería tocarlo. No es una anomalía estadística que haya que afinar para reducir ruido.
- La propuesta lleva **evidencia** (qué se tocó, quién, qué cambió antes), no solo una puntuación.
- La acción pasa por **guardas**. Si falta contexto, no se actúa.
- La salida llega a las herramientas del cliente, en un formato estándar y firmado.

---

## 5. Estrategia: dónde competir y dónde no

### El mercado está saturado en esto

- Suites de observabilidad con IA para causa raíz sobre la telemetría que ya recolectan.
- Asistentes de incidentes y "SRE con IA" que leen logs y métricas.
- Remediación de Kubernetes de código abierto y herramientas de runbooks.

**No conviene competir ahí con un "otro RCA con IA".** Cada proveedor grande tiene más datos, más distribución y presupuesto.

### Dónde sí hay espacio (Hipótesis)

| Espacio | Por qué es defendible | Qué hay que probar |
|---|---|---|
| **Causas que la telemetría no ve** (kernel, TLS, scheduler, cambios, señuelos) | Los proveedores se alimentan de métricas, logs y trazas. eBPF y datos de cambio son otra fuente | Que los clientes sufran incidentes cuya causa estaba en esas fuentes, y que los detectemos antes |
| **Confianza en la acción** (guardas, aprobación, auditoría, evidencia) | Lo que frena la adopción de remediación con IA es el miedo a que rompa algo. La seguridad se vuelve el producto | Que equipos de plataforma y seguridad paguen por poder activar la acción automática con control |
| **Neutralidad y datos locales** | Los clientes con varias herramientas, o con restricciones de datos, no quieren otro silo | Que la integración con su stack sea más fácil que reemplazarlo |

### Dónde empezar (cuña): mi recomendación

Un pitch con cinco módulos suena disperso. Los inversionistas preguntarán por **una cuña**: un producto con comprador claro, valor en días y una prueba medible.

| Opción | Comprador | A favor | En contra |
|---|---|---|---|
| **A. Engaño + aislamiento seguro** (eBeeControl) | Seguridad y plataforma | Señal casi sin falsos positivos, no depende de telemetría de terceros, diferenciador claro | Falta el stream real de Tetragon, el montaje de señuelos y una prueba en un clúster real. Hay que evitar competir con seguridad de runtime ya instalada (reglas de detección, etc.) |
| **B. Certificados sombra** (Tlapix) | Plataforma e infraestructura | Dolor medible: los vencimientos causan caídas. El inventario de certificados que nadie administra es un diferenciador | Falta ACME completo y daemon conectado. No ve TLS 1.3. Hay herramientas conocidas de gestión de certificados |
| **C. Cambio → causa → acción** (OllinAI + un sensor) | Ingeniería y SRE | Encaja con la historia de causa raíz: la mayoría de los incidentes empiezan con un cambio | Es el espacio más concurrido (métricas DORA, riesgo de despliegue) |

**Recomendación:** presentar la plataforma como visión y llevar **A** como cuña, con **B** como segundo producto. Razón: A es donde la diferencia con el mercado es más fácil de demostrar y de medir (cero ruido, acción segura). C se usa como contexto que enriquece A, no como cabeza de lista.

Esto es una recomendación para decidir juntos, no una conclusión validada. Hay que contrastarla con entrevistas a clientes antes de comprometerse. **Decisión (2026-12-08): el dueño del proyecto eligió A.** El plan está en el repositorio de eBeeControl (`docs/WEDGE-E2E.md`).

---

## 6. Posicionamiento propuesto

```mermaid
quadrantChart
  title Posicionamiento propuesto (ilustrativo, no medido)
  x-axis "Solo observa" --> "Actúa con control"
  y-axis "Atado a un proveedor" --> "Neutral y local"
  quadrant-1 "Aquí queremos estar"
  quadrant-2 "Neutral pero pasivo"
  quadrant-3 "Silo que solo observa"
  quadrant-4 "Actúa, pero atado"
  "Suites de observabilidad con IA": [0.25, 0.2]
  "Asistentes de incidentes con IA": [0.35, 0.3]
  "Remediación K8s de código abierto": [0.7, 0.6]
  "Seguridad de runtime": [0.45, 0.55]
  "TitanOps (objetivo)": [0.85, 0.85]
```

La posición de TitanOps es el **objetivo**, no el estado actual: hoy el ejecutor autónomo es ⚪ y los exportadores no se probaron contra proveedores reales.

---

## 7. Modelo de negocio (Hipótesis)

| Capa | Qué incluye | Comprador |
|---|---|---|
| Núcleo abierto | Módulos y esquema de eventos. Atrae adopción y confianza | Ingenieros |
| Plataforma de pago | Aprobaciones, auditoría exportable, guardas avanzadas, interfaz multi-clúster | Plataforma, seguridad |
| Empresarial | SSO, RBAC fino, cumplimiento, soporte | Empresas reguladas |

- Precio por clúster o por nodo. Aún sin validar.
- **Decisión pendiente:** las licencias hoy son inconsistentes (el README dice MIT, el repositorio de titanops no tiene LICENSE, y Quack lleva un texto sin licencia estándar). Hay que resolverlo antes de hablar con inversionistas.

---

## 8. Lo que un inversionista va a preguntar

| Pregunta | Respuesta honesta hoy |
|---|---|
| ¿Funciona en un clúster real? | Casi nada se ha probado de punta a punta. Quack tiene una medición reportada por el autor. El resto está construido con pruebas unitarias |
| ¿Cuál es la cuña? | Propuesta: engaño y aislamiento seguro; certificados sombra después. Falta validarla con clientes |
| ¿Por qué no lo hace Datadog o Dynatrace? | Trabajan sobre la telemetría que recolectan y están atados a su plataforma. Nuestra apuesta es otra fuente de señales y neutralidad. Es una hipótesis, hay que demostrarla |
| ¿Qué tan seguro es dejar que actúe? | Es el punto central: observar por defecto, aprobación, límites y auditoría, con pruebas de mutación sobre las guardas. Falta el ejecutor real y una prueba en un clúster |
| ¿Cuál es el foso? | Datos de kernel y de cambio propios, la capa de confianza para actuar y la neutralidad. Ninguno está probado como foso |
| ¿Equipo y foco? | Cinco módulos y un proyecto hermano con un equipo pequeño es un riesgo de dispersión. La cuña lo mitiga |
| ¿Métricas de éxito? | Tiempo hasta el primer hallazgo (instalar y ver valor), tasa de falsos positivos, porcentaje de acciones aprobadas, reducción de MTTR en pilotos |

---

## 9. Estructura sugerida de la presentación (12 láminas)

1. **Problema:** más telemetría, mismos incidentes. Las causas viven fuera de lo que se mide.
2. **Por qué ahora:** eBPF madurando, sched_ext en el kernel, IA que propone pero no se le confía una acción.
3. **Solución:** ver lo que la telemetría no ve, actuar con control.
4. **Diagrama a 35,000 pies** (sección 2).
5. **Demostración:** el caso de la sección 4.
6. **Diferenciador:** los tres pilares.
7. **Mercado y competencia:** dónde no competimos y dónde sí.
8. **Cuña y producto inicial.**
9. **Modelo de negocio.**
10. **Estado honesto y evidencia:** tabla 🟢🟡⚪.
11. **Plan de 90 días:** una prueba de punta a punta en un clúster real, 10 a 15 entrevistas, un piloto.
12. **Qué pedimos.**

---

## 10. Plan de 90 días (propuesta)

| Semanas | Objetivo | Resultado que se puede mostrar |
|---|---|---|
| 1 a 4 | La cuña de punta a punta en un clúster de pruebas: señuelo → incidente → aprobación → NetworkPolicy → evento firmado | Un video y un documento reproducible. Mueve eBeeControl de 🟡 a 🟢 en ese tramo |
| 1 a 6 | 10 a 15 entrevistas con equipos de plataforma y seguridad | Qué dolor pagan, a quién le compran, qué los frena |
| 4 a 8 | Cerrar los huecos de seguridad pendientes (OllinAI PR #7, rotar el token expuesto, licencias) | Lista de verificación firmada |
| 6 a 12 | Un piloto con un cliente o aliado | Primeras métricas: tiempo al primer hallazgo, falsos positivos |

---

## Fuentes en este repositorio

[STATUS.md](STATUS.md) · [product-review-2026-12.md](product-review-2026-12.md) · [safety-defaults.md](safety-defaults.md) · [gateway-auth.md](gateway-auth.md) · [adr/0001-vendor-neutral-integration.md](adr/0001-vendor-neutral-integration.md) · [adr/0002-kubernetes-scope.md](adr/0002-kubernetes-scope.md) · [export-sinks.md](export-sinks.md) · [sources-and-enrichers.md](sources-and-enrichers.md)
