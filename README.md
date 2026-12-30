# Monitor Designa

[Estado público](https://d36xvttnfo5t0t.cloudfront.net/) · [JSON público](https://d36xvttnfo5t0t.cloudfront.net/status.json)

El monitor comprueba servicios HTTP desde México Central cada cinco minutos. El sitio agrupa los servicios por proyecto, permite buscar y filtrar por nodo o estado, y muestra gráficas y una cronología de caídas y recuperaciones. Los horarios visibles son de Ciudad de México.

## Operación diaria

Busca un servicio por nombre o identificador en la [página de estado](https://d36xvttnfo5t0t.cloudfront.net/). Al abrir su ficha puedes copiar el ID y desplegar **Comandos de terminal**. Los comandos usan ese ID y omiten el perfil de AWS. Ajusta los valores de ejemplo antes de ejecutarlos en tu terminal. Si el sitio ya no está activo, aún puedes abrir la ficha desde la cronología mientras conserve algún evento público.

Instala Go 1.26.12 o posterior, AWS CLI v2 y configura el perfil AWS con acceso a la tabla. El catálogo activo está en DynamoDB, en la tabla `designa-uptime-endpoints`. Los cambios se leen al inicio de la siguiente ronda.

```bash
export AWS_PROFILE=designa AWS_REGION=mx-central-1
make cli
./monitor sites list
./monitor sites list --group UPA
./monitor sites list --node nodo-01
./monitor sites update upa-moodle --node-name servidor-interno --node-alias nodo-01
./monitor sites add --name "Nuevo servicio" --url https://ejemplo.mx/health --group Designa
./monitor sites disable nuevo-servicio
./monitor sites enable nuevo-servicio
```

Los valores de nodo son ejemplos. Elige un alias estable por servidor. La CLI muestra información interna, incluido el nombre real. La web publica únicamente el alias. Si falta, verás «Sin asignar». Usa nombres de sitio y grupo aptos para publicación. Los cambios simultáneos de un registro se rechazan para evitar sobrescribir otra edición.

También puedes editar en la consola de DynamoDB. Conserva la clave `pk=ENDPOINT` y el `slug` estable. Sigue los campos y tipos de [la carga inicial](seed/sites.json). Cada sitio tiene nombre, URL pública completa, grupo, nodo, alias, orden, estado habilitado, método GET, límite de 1 a 30 segundos y de 1 a 3 intentos. Para suspender un sitio cambia `enabled` a falso. La importación condicional solo añade filas ausentes. Terraform administra la tabla y deja sus registros a los operadores.

## Cómo funciona

1. EventBridge Scheduler invoca una Lambda Go ARM64 en `mx-central-1`. El horario UTC identifica la ronda. Las repeticiones no suman muestras.
2. La función carga el catálogo, verifica TLS y consulta hasta 50 sitios en paralelo. Sigue hasta tres redirecciones. Acepta 200–208, 226 y 300–308. Confirma las caídas nuevas con pausas de 2 y 10 segundos. Un servicio ya caído se consulta una vez por ronda. El primer éxito cierra la caída.
3. S3 privado conserva el estado condicionado por ETag, muestras durante 90 días, agregados diarios durante 730 días y eventos. Ante una interrupción se reanuda la publicación pendiente. Si el catálogo falla, se usa la última copia válida, se muestra un aviso y se activa la alarma de error. Una primera lectura inválida impide publicar datos ficticios.
4. CloudFront sirve el frontend y `status.json` desde otro bucket privado mediante OAC, con caché de 60 segundos. Solo se publican los campos definidos en `internal/monitor/state.go`. Los servidores reales, las URL de sondeo y los chats no se incluyen. El tablero marca los datos desactualizados al superar los 10 minutos.
5. En modo activo, Telegram recibe un resumen inicial y los cambios de estado. No se crean tickets. El envío se registra por chat. Un fallo tras la aceptación de Telegram y antes de guardar el acuse podría repetir un aviso.

La disponibilidad es el porcentaje de observaciones exitosas, sin rellenar periodos sin medición. Cada ronda aporta una observación por sitio. La latencia media excluye intentos sin respuesta HTTP. Las gráficas agrupan por intervalos de 30 minutos, 4 horas, 12 horas, 7 días y meses para 24 h, semana, 30 días, año y acumulado. Se muestran los últimos 100 eventos. No se importa el historial de Upptime.

## Despliegue

Se requieren Terraform 1.12 o posterior, Go, Make y zip. El proveedor principal usa México y el alias global usa Virginia para CloudFront, WAF y facturación. El plan Free requiere una ACL exclusiva y una suscripción activa. Los buckets bloquean el acceso público. El dominio gratuito utiliza HTTPS sin cambios de DNS.

### Preparar el entorno

En una cuenta nueva, inicializa y revisa el pequeño módulo de arranque antes de crear el bucket de estado. Conserva su estado de forma privada. Si el bucket ya existe, reutilízalo mediante `terraform -chdir=terraform init -backend-config="bucket=NOMBRE_DEL_BUCKET"`. El backend remoto cifra y versiona el estado y utiliza el bloqueo nativo de S3.

```bash
export AWS_PROFILE=designa AWS_REGION=mx-central-1
terraform -chdir=terraform/bootstrap init
terraform -chdir=terraform/bootstrap plan -out=bootstrap.tfplan
terraform -chdir=terraform/bootstrap apply bootstrap.tfplan
make init
```

Crea `terraform/deploy.auto.tfvars` localmente. El archivo se ignora en Git. Sustituye la dirección de ejemplo antes de desplegar.

```hcl
mode              = "paused"
alert_email       = "operaciones@example.com"
activate_cost_tag = false
```

### Revisar y aplicar

```bash
make test
make validate
make plan
terraform -chdir=terraform apply ../build/deploy.tfplan
make seed
terraform -chdir=terraform output -raw site_url
```

Cambia el modo en el archivo local y repite `make plan` y la aplicación del plan revisado en cada transición. No reemplaces el archivo local de una instalación ya desplegada.

| Modo | Comportamiento |
| --- | --- |
| `paused` | Detiene la programación y las acciones de alarma. La página conserva la última medición. |
| `pilot` | Mide y publica cada cinco minutos sin mensajes de Telegram. |
| `live` | Añade notificaciones de Telegram. |

En el piloto comprueba la entrega de SNS mediante el enlace de confirmación enviado al correo configurado. CloudWatch mantiene los logs 14 días y alerta por fallos de ejecución o dos periodos sin invocaciones.

```bash
aws logs tail /aws/lambda/designa-uptime --since 30m
./scripts/pilot-report.py
```

El informe evalúa las últimas 576 franjas completas desde CloudWatch. Se requieren al menos 574 rondas exitosas, p95 inferior a 120 segundos y costo mensual proyectado menor de USD 5. El cálculo supone 256 MB y la tarifa ARM64 de México de USD 0.000014 por GB-segundo, más USD 0.65 aproximados de otros servicios. El costo real depende del tráfico y las cuotas compartidas.

### Avisos y costos

Durante el piloto, configura Telegram desde una terminal con Python 3 y AWS CLI. En [@BotFather](https://t.me/BotFather), usa `/mybots`, elige el bot y copia su **API Token**. Si necesitas crear uno, usa `/newbot`.

```bash
AWS_PROFILE=designa ./scripts/configure-telegram.sh
```

1. Pega el token en el campo oculto. El asistente comprueba el token con Telegram y muestra el usuario del bot.
2. Agrega el bot al grupo y envía allí el comando `/start@NombreDelBot` que muestra el asistente. Para recibir avisos en privado, abre el chat con el bot y envía `/start`.
3. Vuelve a la terminal y pulsa **Enter** para buscar. Elige el número de la lista o varios separados por comas. Las entradas quedan ocultas. Si ya conoces el ID, puedes introducirlo en lugar de buscar. Conserva el signo negativo cuando corresponda.

La búsqueda usa [eventos pendientes de Telegram](https://core.telegram.org/bots/api#getting-updates), que se conservan hasta 24 horas. Si la lista está vacía, envía el comando otra vez y repite la búsqueda. Si otro servicio procesa los eventos o existe un webhook, introduce el ID manualmente o usa `@canal` para un canal público. El asistente conserva el webhook.

Tras verificar los chats, el script guarda tres parámetros Standard SecureString en SSM bajo `/designa-uptime/NOTIFICATION_TELEGRAM` y los sufijos `_BOT_KEY` y `_CHAT_ID`. Conserva los secretos fuera del repositorio. La configuración no envía mensajes de prueba ni cambia el modo del monitor. Valida el informe antes de pasar a `live`.

El presupuesto mensual de USD 15 avisa al superar USD 5, 10 y 15. Es un aviso, no un tope de gasto. AWS puede tardar hasta 24 horas en reconocer la etiqueta `DesignaUptime`. Cuando aparezca en el comando siguiente, deja `activate_cost_tag = true` en la configuración local y aplica el plan para que el filtro por proyecto acumule costos.

```bash
aws --region us-east-1 ce list-cost-allocation-tags --tag-keys DesignaUptime
```

### Pruebas y recuperación

- `make test` ejecuta las pruebas Go con detección de carreras, análisis estático y pruebas en Python 3 del informe y del asistente de Telegram con datos simulados.
- `npm install --prefix tests/web --no-save playwright` y `make test-web` prueban la interfaz local con Chrome, datos simulados y múltiples tamaños de pantalla. Para Chromium de Playwright, configura `PLAYWRIGHT_CHANNEL=chromium`.
- Si necesitas revertir el motor, aplica primero el modo `paused` y conserva los buckets y la tabla. La versión previa está en el commit `eb9f826fd70621d6dc30ebb7ca81e38121c1d456`, con la referencia local `pre-aws-uptime-20261229`. Restaura la configuración desde ese commit y habilita los workflows de Upptime solo si se decide reanudar ese sistema. La rama `gh-pages` permanece intacta.
