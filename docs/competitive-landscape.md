# Panorama competitivo y proyectos relacionados

**Última verificación: 2026-12-30.** Este documento es una referencia viva para tener en consideración a otros proyectos de
código abierto que tocan el mismo terreno que TitanOps. No es un estudio de mercado ni una comparación de funciones.

Documentos relacionados: [strategy-positioning.md](strategy-positioning.md) (estrategia; su tabla de 2026-12-08 es una
**foto fija** y no se actualiza), [landscape-overview.md](landscape-overview.md) (sección "Related open-source projects", en
inglés), [STATUS.md](STATUS.md) (qué existe hoy), [mcp-server.md](mcp-server.md), [decisions.md](decisions.md).

## 1. Propósito y cómo actualizar

Sirve para dos cosas: no repetir lo que otros ya hacen bien, y ver con qué proyectos conviene integrarse en vez de competir.

> **Advertencia.** Las estrellas de GitHub miden popularidad, no calidad ni adopción real. Un proyecto con pocas estrellas
> puede estar en producción en muchos sitios, y uno con muchas puede estar casi sin uso. Se citan solo para dar una escala.

Reglas de este documento:

- Solo hay datos verificados con los comandos de abajo, o con la fuente citada. Lo que no se pudo comprobar dice **no verificado**.
- "Nadie más hace X" **no está verificado** para nada de lo que sigue. Lo único que se puede afirmar es "no lo encontré en lo
  revisado el 2026-12-30".
- Al actualizar, cambie la fecha de arriba, la de la tabla y las notas que dependan de los números.

Para cada repositorio `<owner>/<repo>`:

```sh
gh api repos/<owner>/<repo> --jq '{stars:.stargazers_count,pushed:.pushed_at,license:.license.spdx_id,archived:.archived,desc:.description}'
gh api repos/<owner>/<repo>/releases/latest --jq .tag_name
```

`NOASSERTION` en la licencia significa que GitHub no la reconoció: hay que leer el archivo `LICENSE`. Si un repositorio no
publica "releases" (solo etiquetas), el segundo comando falla. Todos los repositorios de abajo devolvieron una release el
2026-12-30.

## 2. Datos verificados (2026-12-30)

Fuente de estrellas, licencia, último push y release: la API de GitHub con los comandos de arriba. La licencia SPDX salió
reconocida en todos los casos (ninguno devolvió `NOASSERTION`) y ninguno está archivado.

### Agentes de IA, diagnóstico y observabilidad (donde NO queremos competir)

| Proyecto | Repositorio | Estrellas | Licencia | Último push | Última release | Qué es (según su README) | Relación con módulos de TitanOps |
|---|---|---|---|---|---|---|---|
| kagent | [kagent-dev/kagent](https://github.com/kagent-dev/kagent) | 4874 | Apache-2.0 | 2026-12-30 | v1.1.1 | Marco para definir y ejecutar agentes de IA dentro de Kubernetes, con herramientas por MCP | Plataforma donde un agente podría usar a TitanOps como herramienta (gateway, servidor MCP) |
| HolmesGPT | [HolmesGPT/holmesgpt](https://github.com/HolmesGPT/holmesgpt) | 4294 | Apache-2.0 | 2026-12-30 | 0.50.0 | Agente que investiga incidentes y busca causas raíz en cualquier stack | Hace el análisis de causa raíz (RCA) que no queremos repetir. Cliente posible de nuestro MCP |
| k8sgpt | [k8sgpt-ai/k8sgpt](https://github.com/k8sgpt-ai/k8sgpt) | 8417 | Apache-2.0 | 2026-12-30 | v0.4.41 | Recorre el clúster con analizadores y pide a un modelo de lenguaje que explique los hallazgos | Igual que HolmesGPT. Ya expone MCP con `k8sgpt serve --mcp` (README) |
| Coroot | [coroot/coroot](https://github.com/coroot/coroot) | 8075 | Apache-2.0 | 2026-12-26 | v1.30.4 | Observabilidad y APM de código abierto con instrumentación eBPF, SLO y RCA asistido por IA | Se solapa con Earthworm (observabilidad con eBPF) y con la parte de RCA |
| Inspektor Gadget | [inspektor-gadget/inspektor-gadget](https://github.com/inspektor-gadget/inspektor-gadget) | 2999 | Apache-2.0 | 2026-12-30 | v0.59.1 | Conjunto de "gadgets" eBPF para recolectar datos e inspeccionar clústeres Kubernetes y hosts Linux | Fuente posible de eventos (idea, ver sección 4) |
| Inspektor Gadget MCP | [inspektor-gadget/ig-mcp-server](https://github.com/inspektor-gadget/ig-mcp-server) | 29 | Apache-2.0 | 2026-08-13 | v0.0.1-beta.5 | Servidor MCP que deja a un modelo ejecutar gadgets; su README menciona un modo de solo lectura | Comparable a nuestro servidor MCP de lectura, mucho más pequeño en uso y aún beta |
| Grafana Beyla | [grafana/beyla](https://github.com/grafana/beyla) | 2177 | Apache-2.0 | 2026-12-30 | v3.46.0 | Autoinstrumentación de aplicaciones web y métricas de red con eBPF | Alternativa o fuente de telemetría para Earthworm |
| OpenTelemetry eBPF Instrumentation (OBI) | [open-telemetry/opentelemetry-ebpf-instrumentation](https://github.com/open-telemetry/opentelemetry-ebpf-instrumentation) | 659 | Apache-2.0 | 2026-12-29 | v1.0.1 | Instrumentación OpenTelemetry sin tocar código, con eBPF | Igual que Beyla. Salida OTLP, que TitanOps ya acepta como entrada (ADR 0001) |

### Seguridad, respuesta, engaño y otros

| Proyecto | Repositorio | Estrellas | Licencia | Último push | Última release | Qué es (según su README) | Relación con módulos de TitanOps |
|---|---|---|---|---|---|---|---|
| Falco | [falcosecurity/falco](https://github.com/falcosecurity/falco) | 9772 | Apache-2.0 | 2026-12-21 | 0.45.2 | Seguridad en tiempo de ejecución para entornos nativos de la nube | Fuente de eventos de seguridad |
| Falco Talon | [falcosecurity/falco-talon](https://github.com/falcosecurity/falco-talon) | 225 | Apache-2.0 | 2026-12-30 | v0.3.0 | Motor de respuesta: reacciona a eventos de Falco con acciones sobre Kubernetes | El vecino más cercano de la "capa de acción segura". Ver sección 3 |
| Tetragon | [cilium/tetragon](https://github.com/cilium/tetragon) | 5379 | Apache-2.0 | 2026-12-30 | v1.8.0 | Observabilidad de seguridad y control en tiempo de ejecución con eBPF | Base de eBeeControl y de la cuña (ver [architecture.md](architecture.md)). Complemento, no rival |
| Koney | [dynatrace-oss/koney](https://github.com/dynatrace-oss/koney) | 100 | AGPL-3.0 | 2026-12-30 | v0.3.0 | Operador de Kubernetes que define políticas de engaño: honeytokens y rutas falsas, con eBPF para detectar el acceso | Base de los señuelos de eBeeControl. Solo integración por CRD (ver sección 5) |
| Gthulhu | [Gthulhu/Gthulhu](https://github.com/Gthulhu/Gthulhu) | 420 | Apache-2.0 | 2026-12-30 | v2.0.0 | Plataforma de planificación en tiempo de ejecución con Kubernetes, eBPF y `sched_ext` | Se solapa con Quack (scheduler) |
| cert-manager | [cert-manager/cert-manager](https://github.com/cert-manager/cert-manager) | 14232 | Apache-2.0 | 2026-12-30 | v1.22.0 | Emite y renueva certificados TLS en Kubernetes | La renovación de certificados ya existe y está muy extendida. Relevante para Tlapix |

Notas de datos:

- **Koney** lo publica la organización `dynatrace-oss` (Dynatrace, empresa), pero es código abierto con licencia AGPL-3.0 según la
  API de GitHub. Ambas cosas son ciertas: el origen es corporativo y la licencia es de copyleft fuerte.
- **cloudleaf-k8s** (anotado el 2026-12-08, ~0 estrellas, idea parecida a la pareja B de decoys): **no se volvió a verificar** en
  esta pasada. No se incluye en las tablas hasta repetir la búsqueda.
- **HolmesGPT y CNCF Sandbox: verificado.** Su README dice que es un proyecto sandbox de la CNCF, y la
  [página de la CNCF](https://www.cncf.io/projects/holmesgpt/) dice "accepted to CNCF on October 8, 2025 at the Sandbox
  maturity level". La descripción del repositorio también dice "CNCF Sandbox Project". Las estrellas de la tabla (4294)
  difieren de las 4292 anotadas antes porque el número cambia a diario.
- **kagent y CNCF:** la [página de la CNCF](https://www.cncf.io/projects/kagent/) dice "accepted to CNCF on May 22, 2025 at
  the Sandbox maturity level". Es dato adicional al brief original.
- **k8sgpt `serve --mcp`: verificado** en su README (`k8sgpt serve --mcp`, y `--mcp-http` con `--mcp-port` para HTTP). Qué
  herramientas expone y si alguna escribe: **no verificado**.
- **Inspektor Gadget MCP:** el README del servidor menciona un "Read-only mode" y el indicador `-read-only`. Qué es
  exactamente una operación "no destructiva" ahí: **no verificado**.
- Falco Talon: las acciones disponibles según [su documentación](https://falco-talon.github.io/docs/actionners/list/) incluyen
  `kubernetes:terminate`, `label`, `annotation`, `networkpolicy` (bloquea la salida de un pod), `exec`, `script`, `log`,
  `download` y `tcpdump`. Si existe un paso de aprobación humana: **no verificado**
  (no aparece en el README ni en la lista de acciones que revisé).
- Beyla y OBI: la relación histórica entre ambos (si uno nació del otro) **no verificado**, no se afirma.
- Coroot: que exponga MCP **no verificado**.

## 3. Dónde se solapa, dónde complementa, qué considerar

Punto de partida (ver [strategy-positioning.md](strategy-positioning.md)): TitanOps es **un solo producto modular**. No
competimos en análisis de causa raíz con IA, porque HolmesGPT, k8sgpt y Coroot ya lo hacen. El valor está en combinar señales
de alta precisión (señuelos, kernel, cambios de datos) con una **respuesta aprobada por una persona** (la "capa de acción
segura"): pareja A "manos seguras para agentes de IA", pareja B señuelos, pareja C cambios de datos. Y en la neutralidad
con Apache-2.0.

Sobre MCP: exponer lectura por MCP ya es común (k8sgpt, Inspektor Gadget). Nuestro servidor MCP de solo lectura
([mcp-server.md](mcp-server.md), PR #92) es una **base**, no un diferenciador. El diferenciador sería **proponer, aprobar y
deshacer con auditoría** (F4, ⚪ planeado, aún no existe). Mientras F4 no exista, no hay nada que demostrar en ese terreno.

**Sobre la originalidad:** que nadie más haga esto **no está verificado**. Solo se puede decir "no encontré un proyecto de
código abierto que lo haga, en lo revisado el 2026-12-30". La revisión fue por README y descripciones, no por lectura de código.

| Proyecto | Dónde se solapa | Dónde complementa | Qué conviene considerar |
|---|---|---|---|
| kagent | Poco. Es un marco de agentes, no una capa de control de acciones | Los agentes de kagent podrían llamar a TitanOps como servidor de herramientas | Probar nuestro servidor MCP con un agente de kagent. Vigilar si añaden aprobación de acciones |
| HolmesGPT | RCA y modo de investigación continua | Sus conclusiones podrían ser propuestas que una persona aprueba en TitanOps | No construir RCA. Que su salida pueda convertirse en una propuesta (⚪, F4) |
| k8sgpt | Diagnóstico con IA y MCP de lectura | Igual que HolmesGPT | Tomarlo como referencia de la barra mínima en MCP de lectura |
| Coroot | Observabilidad con eBPF, RCA, costo bajo | Puede ser un backend OTLP o Prometheus del que TitanOps lea | No competir en "observabilidad barata con eBPF". Es el rival OSS más cercano en ese punto |
| Inspektor Gadget (+ MCP) | eBPF más IA para depurar, MCP de lectura | Fuente de eventos eBPF para el Source de TitanOps (⚪ idea) | Su MCP es beta y pequeño hoy. Seguir su evolución hacia escritura |
| Falco Talon | **Es el solape más serio con la capa de acción**: respuestas automáticas sobre pods ante eventos de Falco | Tomaría eventos de Falco; TitanOps podría ser el punto con aprobación humana y reversa | Diferenciar por aprobación, deshacer y auditoría, no por "tener acciones". Comprobar si Talon ya tiene aprobación (no verificado) |
| Falco | Detección en tiempo de ejecución | Fuente de eventos | Soportar su salida como Source (⚪ idea) |
| Tetragon | Detección y también aplicación de políticas en el kernel | Ya es base de la cuña con eBeeControl | Cuidar que no se confunda quién aplica qué: Tetragon puede actuar en el kernel, TitanOps decide con aprobación |
| Koney | Engaño con honeytokens, el mismo terreno que eBeeControl | Es el componente de señuelos, no un rival | Integrar solo por CRD (AGPL). La parte propia es la respuesta, no el señuelo |
| Gthulhu | Planificación con `sched_ext`, el mismo terreno que Quack | Podrían medirse entre sí | Decidir si Quack se diferencia o se integra. Sin análisis hecho todavía |
| cert-manager | Renovación de certificados | Tlapix puede apoyarse en él o complementarlo (detectar certificados sin gestionar, predicción) | Tlapix no debe prometer "renovar certificados" como diferenciador. Lo propio es detectar y predecir |
| Beyla / OBI | Instrumentación eBPF genérica | Entrada OTLP para Earthworm | La telemetría genérica con eBPF se está estandarizando. No es un foso |

## 4. Qué vigilar y posibles integraciones

### Qué vigilar

Cambios que alterarían el plan. Revisar al actualizar el documento:

- Un proyecto de código abierto que publique una **capa de acciones con aprobación humana** (proponer, aprobar, deshacer,
  auditar). Hoy no encontré ninguno en lo revisado, y esa ausencia no está verificada. Mirar en especial Falco Talon, kagent y
  HolmesGPT.
- Servidores MCP con **herramientas de escritura** (k8sgpt, Inspektor Gadget MCP, kagent). Cómo las limitan es lo importante.
- **Acciones de respuesta con eBPF** (por ejemplo, Tetragon o Falco Talon aislando una carga) y si ya traen aprobación.
- Cambios de licencia de cualquiera de los proyectos de arriba (ver sección 5).
- Un proyecto con idea parecida a la pareja B (señuelos más contención reversible): volver a buscar `cloudleaf-k8s` y similares.
- Que Inspektor Gadget MCP salga de beta, o que Gthulhu y Quack converjan.

### Posibles integraciones

⚪ **Ideas, no compromisos.** Ninguna está en el plan ni en [STATUS.md](STATUS.md).

- Consumir eventos de **Inspektor Gadget**, **Tetragon** o **Falco** como `Source` de TitanOps (ver
  [sources-and-enrichers.md](sources-and-enrichers.md)).
- Exponer TitanOps a **kagent** (y a HolmesGPT) como servidor de herramientas por MCP, para que sus agentes propongan
  acciones que una persona aprueba.
- Aceptar la salida OTLP de **Beyla** y **OBI** como fuente de telemetría.
- Leer de **Coroot** como backend por OTLP o Prometheus.

## 5. Licencias a tener presente

- **Koney es AGPL-3.0.** La política de [third-party-code-policy.md](third-party-code-policy.md) dice que el código AGPL no se
  copia, no se importa ni se redistribuye con TitanOps. TitanOps solo habla con Koney por sus CRD, como programas separados.
  Nunca se copia código de Koney.
- Productos con licencia BSL, SSPL o Elastic son **propietarios** según el
  [ADR 0005](adr/0005-no-proprietary-software-required.md). TitanOps no puede exigirlos para funcionar. Solo pueden ser
  adaptadores opcionales, apagados por defecto.
- Todos los demás proyectos de este documento tienen licencia Apache-2.0 según la API de GitHub el 2026-12-30. Una licencia
  puede cambiar entre versiones: revisar `LICENSE` antes de depender de una nueva.
- Apache-2.0 en TitanOps es parte de la propuesta de neutralidad. Si un proyecto de arriba cambiara a una licencia no abierta,
  hay que reevaluar cualquier integración propuesta.
