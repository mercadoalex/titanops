# One verifier Job (docs/e2e-kind.md). Rendered by lib.sh with envsubst and exactly these variables:
#   JOB_NAME JOB_NAMESPACE JOB_SERVICE_ACCOUNT VERIFIER_IMAGE JOB_ARGS JOB_DEADLINE
#   CLIENT_SECRET INGEST_CLIENT_LABEL
# JOB_ARGS is a JSON array of strings (a valid YAML flow sequence). The image has no shell, so
# the binary is called directly. Mounts:
#   /pki/ca      ConfigMap e2e-core-ca (the public CA certificate of the core, ca.crt)
#   /pki/client  Secret CLIENT_SECRET (tls.crt, tls.key); optional so that "no certificate" is a Job
#                that names a Secret that does not exist
#   /pki/token   Secret e2e-verifier-token (key token); exists in the titanops namespace only
# No secret value is written in this template.
apiVersion: batch/v1
kind: Job
metadata:
  name: ${JOB_NAME}
  namespace: ${JOB_NAMESPACE}
  labels:
    app.kubernetes.io/part-of: titanops-e2e
spec:
  backoffLimit: 0
  activeDeadlineSeconds: ${JOB_DEADLINE}
  template:
    metadata:
      labels:
        app.kubernetes.io/part-of: titanops-e2e
        titanops.io/ingest-client: "${INGEST_CLIENT_LABEL}"
    spec:
      restartPolicy: Never
      serviceAccountName: ${JOB_SERVICE_ACCOUNT}
      automountServiceAccountToken: false
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        runAsGroup: 65532
        seccompProfile:
          type: RuntimeDefault
      containers:
        - name: verifier
          image: ${VERIFIER_IMAGE}
          imagePullPolicy: Never
          args: ${JOB_ARGS}
          securityContext:
            allowPrivilegeEscalation: false
            capabilities:
              drop: ["ALL"]
          resources:
            requests:
              cpu: 10m
              memory: 32Mi
            limits:
              memory: 128Mi
          volumeMounts:
            - name: ca
              mountPath: /pki/ca
              readOnly: true
            - name: client
              mountPath: /pki/client
              readOnly: true
            - name: token
              mountPath: /pki/token
              readOnly: true
      volumes:
        - name: ca
          configMap:
            name: e2e-core-ca
        - name: client
          secret:
            secretName: ${CLIENT_SECRET}
            optional: true
        - name: token
          secret:
            secretName: e2e-verifier-token
            optional: true
