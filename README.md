# Backend Huasteca

API de la tienda de artesanías Huasteca. Atiende la interfaz web, valida sesiones, administra el catálogo, registra compras, guarda mensajes de soporte y sirve las imágenes publicadas.

## Qué contiene

- **Sesiones**: verificación de identidad mediante tokens y control de acceso por rol.
- **Productos**: alta, consulta, edición y baja de artículos, con categoría, precio, existencias e imágenes.
- **Ventas**: creación de pedidos y consulta del historial según permisos.
- **Soporte**: mensajes de clientes y vendedores con respuestas de administración.
- **Perfiles**: lectura y actualización de datos personales e imagen de avatar.
- **Archivos**: recepción, almacenamiento y entrega de imágenes subidas.
- **Salud**: verificación simple de que el servicio está activo.

## Qué se puede hacer

- **Cliente**: consultar productos, comprar y enviar mensajes de soporte.
- **Vendedor**: administrar sus propios productos, ver sus ventas y escribir al soporte.
- **Administrador**: administrar todo el catálogo, consultar todas las ventas y usuarios, y responder mensajes pendientes.
- **Sin sesión**: explorar el catálogo y ver el estado del servicio.

## Datos que maneja

- **Usuarios**: identificador, nombre, correo, rol, imagen de perfil y fechas.
- **Productos**: nombre, descripción, precio, categoría, existencias e imágenes.
- **Ventas**: producto, cantidad, total, comprador, vendedor y fecha.
- **Mensajes**: remitente, rol, texto, fecha y respuesta cuando existe.
- **Imágenes**: archivos cargados por los usuarios.

No guarda credenciales de acceso ni datos de pago.

## Ejecutar y verificar

```bash
go build ./...
go vet ./...
go run ./cmd/server
```

La verificación de servicio responde en `GET /health`.

tiren paro son las 2 de la mañana y sigo aqui
