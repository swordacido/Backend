package models

import (
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"
)

type Role string

const (
	RoleADMIN    Role = "ADMIN"
	RoleVENDEDOR Role = "VENDEDOR"
	RoleCLIENTE  Role = "CLIENTE"
)

type OrderStatus string

const (
	OrderStatusPending   OrderStatus = "PENDIENTE"
	OrderStatusPaid      OrderStatus = "PAGADO"
	OrderStatusShipped   OrderStatus = "ENVIADO"
	OrderStatusDelivered OrderStatus = "ENTREGADO"
	OrderStatusCancelled OrderStatus = "CANCELADO"
)

type ReturnStatus string

const (
	ReturnStatusPending  ReturnStatus = "PENDIENTE"
	ReturnStatusApproved ReturnStatus = "APROBADA"
	ReturnStatusRejected ReturnStatus = "RECHAZADA"
)

type ConversationStatus string

const (
	ConversationStatusOpen     ConversationStatus = "ABIERTO"
	ConversationStatusPending  ConversationStatus = "PENDIENTE"
	ConversationStatusResolved ConversationStatus = "RESUELTO"
)

type BanType string

const (
	BanNone      BanType = ""
	BanTemporary BanType = "TEMPORAL"
	BanPermanent BanType = "PERMANENTE"
)

type SellerApplicationStatus string

const (
	SellerAppPending  SellerApplicationStatus = "PENDIENTE"
	SellerAppApproved SellerApplicationStatus = "APROBADA"
	SellerAppRejected SellerApplicationStatus = "RECHAZADA"
)

type User struct {
	ID           primitive.ObjectID `bson:"_id,omitempty" json:"id"`
	Email        string             `bson:"email" json:"email"`
	Name         string             `bson:"name" json:"name"`
	PictureURL   string             `bson:"picture_url" json:"picture_url"`
	Role         Role               `bson:"role" json:"role"`
	GoogleID     string             `bson:"google_id" json:"-"`
	PasswordHash string             `bson:"password_hash,omitempty" json:"-"`
	Ubicacion    string             `bson:"ubicacion,omitempty" json:"ubicacion,omitempty"`
	CreatedAt    time.Time          `bson:"created_at" json:"created_at"`
	UpdatedAt    time.Time          `bson:"updated_at" json:"updated_at"`

	EmailVerified  bool       `bson:"email_verified" json:"email_verified"`
	Disabled       bool       `bson:"disabled" json:"disabled"`
	BanType        BanType    `bson:"ban_type,omitempty" json:"ban_type,omitempty"`
	BanReason      string     `bson:"ban_reason,omitempty" json:"ban_reason,omitempty"`
	BannedUntil    *time.Time `bson:"banned_until,omitempty" json:"banned_until,omitempty"`
	BannedAt       *time.Time `bson:"banned_at,omitempty" json:"banned_at,omitempty"`
	TOTPEnabled    bool       `bson:"totp_enabled" json:"totp_enabled"`
	TOTPSecretEnc  string     `bson:"totp_secret_enc,omitempty" json:"-"`
	TOTPPendingEnc string     `bson:"totp_pending_enc,omitempty" json:"-"`
	TOTPLastStep   int64      `bson:"totp_last_step,omitempty" json:"-"`
	RecoveryHashes []string   `bson:"recovery_hashes,omitempty" json:"-"`
}

type SellerApplication struct {
	ID              primitive.ObjectID      `bson:"_id,omitempty" json:"id"`
	UserID          primitive.ObjectID      `bson:"user_id" json:"user_id"`
	UserName        string                  `bson:"user_name" json:"user_name"`
	UserEmail       string                  `bson:"user_email" json:"user_email"`
	BusinessName    string                  `bson:"business_name" json:"business_name"`
	Reason          string                  `bson:"reason" json:"reason"`
	Products        string                  `bson:"products" json:"products"`
	BusinessProof   string                  `bson:"business_proof" json:"business_proof"`
	Handling        string                  `bson:"handling" json:"handling"`
	Status          SellerApplicationStatus `bson:"status" json:"status"`
	AdminComment    string                  `bson:"admin_comment,omitempty" json:"admin_comment,omitempty"`
	ReviewedBy      *primitive.ObjectID     `bson:"reviewed_by,omitempty" json:"reviewed_by,omitempty"`
	ReviewedAt      *time.Time              `bson:"reviewed_at,omitempty" json:"reviewed_at,omitempty"`
	CreatedAt       time.Time               `bson:"created_at" json:"created_at"`
	UpdatedAt       time.Time               `bson:"updated_at" json:"updated_at"`
}

type Product struct {
	ID             primitive.ObjectID `bson:"_id,omitempty" json:"id"`
	Nombre         string             `bson:"nombre" json:"nombre"`
	Descripcion    string             `bson:"descripcion" json:"descripcion"`
	Precio         float64            `bson:"precio" json:"precio"`
	PrecioOriginal float64            `bson:"precio_original,omitempty" json:"precio_original"`
	Stock          int                `bson:"stock" json:"stock"`
	Categoria      string             `bson:"categoria" json:"categoria"`
	ImagenURL      string             `bson:"imagen_url" json:"imagen_url"`
	Imagenes       []string           `bson:"imagenes" json:"imagenes"`
	VendedorID     primitive.ObjectID `bson:"vendedor_id" json:"vendedor_id"`
	Activo         bool               `bson:"activo" json:"activo"`
	CreatedAt      time.Time          `bson:"created_at" json:"created_at"`
	UpdatedAt      time.Time          `bson:"updated_at" json:"updated_at"`
}

type OrderItem struct {
	ProductoID     primitive.ObjectID `bson:"producto_id" json:"producto_id"`
	ProductoNombre string             `bson:"producto_nombre" json:"producto_nombre"`
	Cantidad       int                `bson:"cantidad" json:"cantidad"`
	PrecioUnitario float64            `bson:"precio_unitario" json:"precio_unitario"`
	Subtotal       float64            `bson:"subtotal" json:"subtotal"`
	VendedorID     primitive.ObjectID `bson:"vendedor_id" json:"vendedor_id"`
	ImagenURL      string             `bson:"imagen_url,omitempty" json:"imagen_url,omitempty"`
}

type Order struct {
	ID              primitive.ObjectID `bson:"_id,omitempty" json:"id"`
	OrderNumber     string             `bson:"order_number" json:"order_number"`
	CompradorID     primitive.ObjectID `bson:"comprador_id" json:"comprador_id"`
	Items           []OrderItem        `bson:"items" json:"items"`
	Total           float64            `bson:"total" json:"total"`
	Status          OrderStatus        `bson:"status" json:"status"`
	PaymentMethod   string             `bson:"payment_method,omitempty" json:"payment_method,omitempty"`
	ShippingAddress string             `bson:"shipping_address,omitempty" json:"shipping_address,omitempty"`
	Notes           string             `bson:"notes,omitempty" json:"notes,omitempty"`
	CreatedAt       time.Time          `bson:"created_at" json:"created_at"`
	UpdatedAt       time.Time          `bson:"updated_at" json:"updated_at"`
}

type Venta struct {
	ID             primitive.ObjectID `bson:"_id,omitempty" json:"id"`
	OrderID        primitive.ObjectID `bson:"order_id,omitempty" json:"order_id,omitempty"`
	OrderNumber    string             `bson:"order_number,omitempty" json:"order_number,omitempty"`
	ProductoID     primitive.ObjectID `bson:"producto_id" json:"producto_id"`
	ProductoNombre string             `bson:"producto_nombre" json:"producto_nombre"`
	Cantidad       int                `bson:"cantidad" json:"cantidad"`
	PrecioUnitario float64            `bson:"precio_unitario" json:"precio_unitario"`
	Total          float64            `bson:"total" json:"total"`
	CompradorID    primitive.ObjectID `bson:"comprador_id" json:"comprador_id"`
	VendedorID     primitive.ObjectID `bson:"vendedor_id" json:"vendedor_id"`
	Status         OrderStatus        `bson:"status,omitempty" json:"status,omitempty"`
	Fecha          time.Time          `bson:"fecha" json:"fecha"`
}

type ReturnRequest struct {
	ID              primitive.ObjectID  `bson:"_id,omitempty" json:"id"`
	OrderID         primitive.ObjectID  `bson:"order_id" json:"order_id"`
	OrderNumber     string              `bson:"order_number" json:"order_number"`
	CompradorID     primitive.ObjectID  `bson:"comprador_id" json:"comprador_id"`
	CompradorName   string              `bson:"comprador_name,omitempty" json:"comprador_name,omitempty"`
	VendedorID      primitive.ObjectID  `bson:"vendedor_id" json:"vendedor_id"`
	ProductoID      primitive.ObjectID  `bson:"producto_id" json:"producto_id"`
	ProductoNombre  string              `bson:"producto_nombre" json:"producto_nombre"`
	Cantidad        int                 `bson:"cantidad" json:"cantidad"`
	Monto           float64             `bson:"monto" json:"monto"`
	Reason          string              `bson:"reason" json:"reason"`
	Status          ReturnStatus        `bson:"status" json:"status"`
	DecisionComment string              `bson:"decision_comment,omitempty" json:"decision_comment,omitempty"`
	ReviewedBy      *primitive.ObjectID `bson:"reviewed_by,omitempty" json:"reviewed_by,omitempty"`
	ReviewedAt      *time.Time          `bson:"reviewed_at,omitempty" json:"reviewed_at,omitempty"`
	CreatedAt       time.Time           `bson:"created_at" json:"created_at"`
	UpdatedAt       time.Time           `bson:"updated_at" json:"updated_at"`
}

type Conversation struct {
	ID             primitive.ObjectID `bson:"_id,omitempty" json:"id"`
	CustomerID     primitive.ObjectID `bson:"customer_id" json:"customer_id"`
	CustomerName   string             `bson:"customer_name" json:"customer_name"`
	CustomerRole   Role               `bson:"customer_role" json:"customer_role"`
	Subject        string             `bson:"subject,omitempty" json:"subject,omitempty"`
	Status         ConversationStatus `bson:"status" json:"status"`
	LastMessage    string             `bson:"last_message,omitempty" json:"last_message,omitempty"`
	LastSenderRole Role               `bson:"last_sender_role,omitempty" json:"last_sender_role,omitempty"`
	LastMessageAt  time.Time          `bson:"last_message_at" json:"last_message_at"`
	UnreadByAdmin  int                `bson:"unread_by_admin" json:"unread_by_admin"`
	UnreadByUser   int                `bson:"unread_by_user" json:"unread_by_user"`
	CreatedAt      time.Time          `bson:"created_at" json:"created_at"`
	UpdatedAt      time.Time          `bson:"updated_at" json:"updated_at"`
}

type ChatMessage struct {
	ID             primitive.ObjectID `bson:"_id,omitempty" json:"id"`
	ConversationID primitive.ObjectID `bson:"conversation_id,omitempty" json:"conversation_id,omitempty"`
	SenderID       primitive.ObjectID `bson:"sender_id" json:"sender_id"`
	SenderName     string             `bson:"sender_name" json:"sender_name"`
	SenderRole     Role               `bson:"sender_role" json:"sender_role"`
	Text           string             `bson:"text" json:"text"`
	CreatedAt      time.Time          `bson:"created_at" json:"created_at"`
	Reply          string             `bson:"reply,omitempty" json:"reply,omitempty"`
	RepliedAt      *time.Time         `bson:"replied_at,omitempty" json:"replied_at,omitempty"`
}

type Review struct {
	ID        primitive.ObjectID `bson:"_id,omitempty" json:"id"`
	ProductID primitive.ObjectID `bson:"product_id" json:"product_id"`
	UserID    primitive.ObjectID `bson:"user_id" json:"user_id"`
	UserName  string             `bson:"user_name" json:"user_name"`
	Rating    int                `bson:"rating" json:"rating"`
	Comment   string             `bson:"comment" json:"comment"`
	CreatedAt time.Time          `bson:"created_at" json:"created_at"`
	UpdatedAt time.Time          `bson:"updated_at" json:"updated_at"`
}

type SellerInfo struct {
	ID         primitive.ObjectID `bson:"_id" json:"id"`
	Name       string             `bson:"name" json:"name"`
	PictureURL string             `bson:"picture_url" json:"picture_url"`
}

type PaginatedResponse struct {
	Items      interface{} `json:"items"`
	Total      int64       `json:"total"`
	Page       int64       `json:"page"`
	Limit      int64       `json:"limit"`
	TotalPages int64       `json:"total_pages"`
}
