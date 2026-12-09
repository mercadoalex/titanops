# Propuesta: módulo para cargas de trabajo de IA en Kubernetes

Fecha: 2026-12-08. Estado: **propuesta**, nada construido. Está en español. El nombre del módulo queda por definir.
Etiquetas: 🟢 Medido · 🟡 Construido · ⚪ Planeado. Lo que es suposición va como **Hipótesis**.

## 1. Por qué un módulo de IA

Las cargas de IA en Kubernetes (inferencia, entrenamiento, agentes) son caras, opacas y traen riesgos nuevos. Kubernetes
no tiene un concepto de "carga de IA": a nivel del orquestador un agente de IA se ve como cualquier contenedor, y lo que
lo hace de IA (SDKs cargados, llamadas salientes a LLM) solo existe en tiempo de ejecución
([ARMO](https://www.armosec.io/blog/ai-workload-discovery/)). Eso encaja con lo que ya hacemos: señales de kernel y
acción segura.

## 2. Qué ya existe en el mercado

| Capacidad | Quién la cubre | Nota |
|---|---|---|
| Uso de GPU y salud del hardware | Datadog GPU Monitoring, exportadores DCGM, AKS GPU profiling (vista previa) | Métricas, bien cubiertas |
| Rendimiento de inferencia por modelo, junto a la salud de la GPU | [Datadog, página de inferencia](https://docs.datadoghq.com/gpu_monitoring/inference) | Los incumbentes ya entraron |
| Descubrimiento de "shadow AI" y de cargas de IA | Nirmata, ARMO, Wallarm | Más enfocado a seguridad y gobierno |
| Trazado causal de latencia de GPU con eBPF | Proyectos de código abierto nuevos, por ejemplo Ingero (CUDA con uprobes y tracepoints del kernel) | Joven, sin adopción comprobada |

Conclusión: **no conviene competir en métricas de GPU**. Queda espacio en lo **causal** y en la **acción**.

## 3. Dónde podemos diferenciarnos (Hipótesis)

1. **Causa en el kernel que las métricas de GPU no ven.** Una publicación técnica reporta que ruido de CPU, red y disco
   en un nodo redujo el rendimiento de inferencia en 20.5%, y que fijar CPUs redujo los cambios de contexto en 96.3%
   ([medición de terceros](https://dev.to/yunwei37/when-cpu-noise-slows-down-gpu-inference-measuring-scheduler-and-irq-impact-with-ebpf-egg)).
   Es una sola fuente. Hay que reproducirlo antes de usarlo en el pitch. Si se confirma, **Quack** (scheduler
   sched_ext) es la pieza que también **arregla** el problema, no solo lo mide: detectar el hilo que alimenta la GPU y
   protegerlo del ruido, con las guardas de la capa de acción segura.
2. **Inventario y contención de agentes de IA:** descubrir qué pods llaman APIs de LLM y qué hacen, y poder
   contenerlos con el mismo flujo de aprobación que eBeeControl.
3. **Señuelos para el mundo de la IA:** llaves de proveedores de LLM y artefactos de modelos como honeytokens, con la
   misma respuesta segura. Requiere comprobar si Koney lo permite (sus políticas son genéricas).
4. **Neutral y en el clúster:** los datos de prompts y modelos no salen del clúster por defecto.

## 4. Alcance por fases (cada fase es un PR o una serie, con aceptación propia)

| Fase | Qué hace | Reutiliza | Estado |
|---|---|---|---|
| **A. Inventario** | Detecta cargas de IA (imágenes, puertos de servidores de modelos, conexiones salientes a dominios de LLM conocidos) y atribuye horas de GPU a namespaces | Interfaz `Source`, exportadores | ⚪ |
| **B. Salud de inferencia** | Lee métricas de vLLM, Triton y DCGM por Prometheus y calcula SLO y pistas de causa | `PrometheusSource` (titanops PR #20), `ContextEnricher` | ⚪ |
| **C. Causa en kernel + acción** | Correlaciona latencia de inferencia con planificación de CPU e interrupciones, y propone o aplica protección vía Quack, con aprobación | Quack, guardas, aprobación (M5) | ⚪, **el diferenciador** |
| **D. Seguridad de IA** | Señuelos de llaves de LLM, contención de agentes, alertas firmadas | eBeeControl, Koney, CloudEvents | ⚪ |

Empezar por A y B es barato y deja la plataforma lista. C es lo que justifica el módulo.

## 5. Límites reales de lo que se puede ver

- Con eBPF se ve el **destino** de una conexión (DNS, y SNI si el cifrado lo deja visible). **No** se ve el contenido de
  los prompts si el tráfico va cifrado. Para eso hace falta un proxy o un gateway de IA, o instrumentación en la
  aplicación. Un descubrimiento por red tampoco ve llamadas con credenciales legítimas por una salida permitida
  ([nota de Repello](https://repello.ai/blog/shadow-ai-detection-playbook)).
- Las sondas sobre CUDA (uprobes) dependen de la versión de la librería y del driver, y de hardware **NVIDIA**.
  AMD y otros aceleradores quedan fuera de la primera versión.
- Probar esto exige **nodos con GPU**. kind y las VMs sin GPU no sirven. Encaja en el nivel T3 de la
  [ADR 0002](adr/0002-kubernetes-scope.md), con costo alto: hay que fijar un tope y destruir los clústeres al terminar.
- Los incumbentes se mueven rápido en este espacio. Cualquier ventaja de métricas se pierde pronto.

## 6. Riesgos

| Riesgo | Mitigación |
|---|---|
| Se parte el equipo entre cuña, SaaS y un vertical nuevo | La fase A y B no empiezan hasta que la cuña de eBeeControl tenga su primera prueba. Decisión explícita del dueño |
| El efecto de ruido de CPU sobre GPU no se reproduce | Reproducirlo en un nodo de pruebas **antes** de construir la fase C. Si no se reproduce, se descarta la fase C |
| Un solo proveedor de GPU | Declararlo en el alcance |
| Costo de las pruebas | Tope de gasto, clústeres efímeros, pruebas de GPU solo semanales |

## 7. Decisiones que necesito

1. ¿Es esto un módulo propio o una extensión de Quack más eBeeControl?
2. ¿Va después de la cuña de eBeeControl? (propongo que sí)
3. ¿Tenemos acceso a nodos con GPU para la prueba de reproducción de la sección 6?
