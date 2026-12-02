# Backend Huasteca

API de la tienda Huasteca. Atiende la interfaz web, valida sesiones, administra el catálogo, registra compras, guarda mensajes de soporte y sirve las imágenes publicadas.

## Qué contiene

- **Sesiones**: autenticación con Google y tokens JWT; control de acceso por rol (cliente, vendedor y administrador).
- **Perfiles**: lectura y actualización de datos personales, imagen de perfil y ubicación de entrega.
- **Productos**: alta, consulta, edición y baja de artículos con categoría, precio, existencias e imágenes.
- **Ofertas**: campo `precio_original` para mostrar precio anterior y porcentaje de descuento en la interfaz.
- **Detalle de producto**: información del vendedor y opiniones con calificación; el administrador puede borrar opiniones.
- **Categorías**: artesanías, ropa, electrodomésticos y ofertas, entre otras.
- **Ventas y pedidos**: creación de pedidos, historial según permisos y actualización de estado por administración.
- **Soporte**: conversaciones, mensajes, contador de no leídos y respuestas de administración.
- **Archivos**: recepción, almacenamiento y entrega de imágenes subidas.
- **Salud**: verificación simple en `GET /health`.

## Endpoints principales

- `GET /api/v1/products`: catálogo con búsqueda, categoría y límite.
- `GET /api/v1/products/:id`: detalle del producto, vendedor incluido.
- `GET|POST /api/v1/products/:id/reviews`: lectura y creación de opiniones.
- `GET|PUT /api/v1/me` y `POST /api/v1/me/upload`: perfil, ubicación y avatar.
- `GET|POST /api/v1/products/mine`, `POST /api/v1/products`, `PUT|DELETE /api/v1/products/:id`: administración de catálogo.
- `GET|POST /api/v1/ventas` y `GET|POST /api/v1/orders`: compras y pedidos.
- `GET|POST /api/v1/chat/conversations` y `GET|POST /api/v1/chat/conversations/:id/messages`: soporte.
- `GET /api/v1/admin/users`, `GET|PATCH /api/v1/admin/orders`, `DELETE /api/v1/admin/reviews/:id`: herramientas de administrador.

## Qué se puede hacer

- **Cliente**: consultar productos y opiniones, comprar y enviar mensajes de soporte.
- **Vendedor**: administrar sus propios productos, ver sus ventas y atender soporte.
- **Administrador**: administrar todo el catálogo, pedidos, usuarios y opiniones, y responder mensajes pendientes.
- **Sin sesión**: explorar el catálogo, ver opiniones y consultar el estado del servicio.

Los favoritos se guardan en el navegador del usuario; el backend no almacena esa preferencia.

## Datos que maneja

- **Usuarios**: identificador, nombre, correo, rol, imagen de perfil, ubicación y fechas.
- **Productos**: nombre, descripción, precio, precio original, categoría, existencias, vendedor e imágenes.
- **Opiniones**: producto, autor, calificación, comentario y fecha.
- **Ventas y pedidos**: productos, cantidades, totales, comprador, vendedor, entrega y estado.
- **Mensajes**: conversación, remitente, texto, fecha, lectura y respuesta cuando existe.
- **Imágenes**: archivos cargados por los usuarios.

No guarda contraseñas ni datos de pago.

## Ejecutar y verificar

```bash
go build ./...
go vet ./...
go test ./...
go run ./cmd/server
```

La verificación de servicio responde en `GET /health`. La configuración local se toma de `.env`, que no se versiona.

## Inicio rápido en Windows

### Scripts disponibles

- **`start.bat`**: descarga las dependencias de Go, compila `huasteca-server.exe`, inicia el servidor y abre `http://localhost:8080` cuando `GET /health` responde. Es el que se usa a diario.
- **`instalar-e-iniciar.bat`**: pensado para una PC Windows nueva. Comprueba si existe `winget`, instala Go (`GoLang.Go`) si falta, agrega `C:\Program Files\Go\bin` al `PATH` de esa ventana y luego llama a `start.bat`.
- **`start.sh`**: alternativa para Linux/macOS; compila y deja el servidor corriendo en segundo plano con salida en `server.log`.
- **`stop.sh`**: detiene el proceso del servidor en Linux/macOS.

Los dos archivos `.bat` se ubican solos en la carpeta del proyecto (`%~dp0`), así que funcionan sin importar desde dónde se abran ni en qué unidad esté el proyecto. La dirección no cambia: el servicio sigue en `http://localhost:8080` y CORS permite `http://localhost:4200`.

`winget` es el gestor de paquetes de Windows 10/11; necesita conexión a internet y, en algunos casos, permisos de administrador. Instala Go, pero **no instala MongoDB**: para la base de datos usa un MongoDB local en `mongodb://localhost:27017/huasteca` o define `MONGO_URI` en `.env`. Si existe `.env`, se usa su configuración; si no, se aplican los valores por defecto. Para detener el servicio, cierra la ventana o pulsa `Ctrl+C`.

## Despliegue

`render.yaml` describe el servicio web de Render: compila con `go build -o huasteca-server-prod ./cmd/server`, usa `healthCheckPath: /health` y recibe `MONGO_URI`, `JWT_SECRET`, `TOTP_ENC_KEY`, `GOOGLE_CLIENT_ID`, `PORT`, `CORS_ORIGINS` y `GIN_MODE` como variables de entorno. En producción, `TOTP_ENC_KEY` debe estar configurada y mantenerse estable entre despliegues; si falta, el servidor no arranca. Conserva cualquier valor ya existente: cambiarlo impide descifrar los secretos 2FA guardados.

El frontend permite el origen `https://huasteca-angular.vercel.app` mediante `CORS_ORIGINS`.
