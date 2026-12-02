package controllers

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"huasteca-backend/internal/database"
	"huasteca-backend/internal/models"
)

type ChatController struct{}

func NewChatController() *ChatController { return &ChatController{} }

func chatCtx(c *gin.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(c.Request.Context(), 10*time.Second)
}

func (cc *ChatController) ensureConversation(ctx context.Context, userID primitive.ObjectID, user models.User) (*models.Conversation, error) {
	col := database.GetCollection("conversations")
	var conv models.Conversation
	err := col.FindOne(ctx, bson.M{"customer_id": userID}, options.FindOne().SetSort(bson.D{{Key: "last_message_at", Value: -1}})).Decode(&conv)
	if err == nil {
		return &conv, nil
	}
	if err != mongo.ErrNoDocuments {
		return nil, err
	}
	now := time.Now()
	conv = models.Conversation{
		ID:            primitive.NewObjectID(),
		CustomerID:    userID,
		CustomerName:  user.Name,
		CustomerRole:  user.Role,
		Subject:       "Soporte",
		Status:        models.ConversationStatusOpen,
		LastMessageAt: now,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if _, err := col.InsertOne(ctx, conv); err != nil {
		return nil, err
	}
	_ = cc.migrateLegacyMessages(ctx, userID, conv.ID)
	return &conv, nil
}

func (cc *ChatController) migrateLegacyMessages(ctx context.Context, userID, convID primitive.ObjectID) error {
	col := database.GetCollection("chat")
	filter := bson.M{"sender_id": userID, "$or": bson.A{
		bson.M{"conversation_id": bson.M{"$exists": false}},
		bson.M{"conversation_id": primitive.NilObjectID},
	}}
	cursor, err := col.Find(ctx, filter, options.Find().SetSort(bson.D{{Key: "created_at", Value: 1}}))
	if err != nil {
		return err
	}
	defer cursor.Close(ctx)
	var legacy []models.ChatMessage
	if err := cursor.All(ctx, &legacy); err != nil {
		return err
	}
	for _, msg := range legacy {
		_, _ = col.UpdateOne(ctx, bson.M{"_id": msg.ID}, bson.M{"$set": bson.M{"conversation_id": convID}})
		if strings.TrimSpace(msg.Reply) != "" {
			reply := models.ChatMessage{
				ID:             primitive.NewObjectID(),
				ConversationID: convID,
				SenderID:       primitive.NilObjectID,
				SenderName:     "Soporte Huasteca",
				SenderRole:     models.RoleADMIN,
				Text:           msg.Reply,
				CreatedAt:      time.Now(),
			}
			if msg.RepliedAt != nil {
				reply.CreatedAt = *msg.RepliedAt
			}
			_, _ = col.InsertOne(ctx, reply)
			_, _ = col.UpdateOne(ctx, bson.M{"_id": msg.ID}, bson.M{"$unset": bson.M{"reply": "", "replied_at": ""}})
		}
	}
	if len(legacy) > 0 {
		cc.refreshConversation(ctx, convID)
	}
	return nil
}

func (cc *ChatController) refreshConversation(ctx context.Context, convID primitive.ObjectID) {
	msgCol := database.GetCollection("chat")
	opts := options.FindOne().SetSort(bson.D{{Key: "created_at", Value: -1}})
	var last models.ChatMessage
	err := msgCol.FindOne(ctx, bson.M{"conversation_id": convID}, opts).Decode(&last)
	update := bson.M{"updated_at": time.Now()}
	if err == nil {
		update["last_message"] = last.Text
		update["last_sender_role"] = last.SenderRole
		update["last_message_at"] = last.CreatedAt
		if last.SenderRole == models.RoleADMIN {
			update["status"] = models.ConversationStatusPending
		} else {
			update["status"] = models.ConversationStatusOpen
		}
	}
	// unread counts
	adminUnread, _ := msgCol.CountDocuments(ctx, bson.M{"conversation_id": convID, "sender_role": bson.M{"$ne": models.RoleADMIN}})
	adminReplies, _ := msgCol.CountDocuments(ctx, bson.M{"conversation_id": convID, "sender_role": models.RoleADMIN})
	_ = adminReplies
	// simpler: unread by admin = messages from user after last admin message; unread by user = admin messages after last user message
	var lastAdmin, lastUser models.ChatMessage
	errA := msgCol.FindOne(ctx, bson.M{"conversation_id": convID, "sender_role": models.RoleADMIN}, options.FindOne().SetSort(bson.D{{Key: "created_at", Value: -1}})).Decode(&lastAdmin)
	errU := msgCol.FindOne(ctx, bson.M{"conversation_id": convID, "sender_role": bson.M{"$ne": models.RoleADMIN}}, options.FindOne().SetSort(bson.D{{Key: "created_at", Value: -1}})).Decode(&lastUser)
	unreadByAdmin := int64(0)
	unreadByUser := int64(0)
	if errU == nil {
		filter := bson.M{"conversation_id": convID, "sender_role": bson.M{"$ne": models.RoleADMIN}}
		if errA == nil {
			filter["created_at"] = bson.M{"$gt": lastAdmin.CreatedAt}
		}
		unreadByAdmin, _ = msgCol.CountDocuments(ctx, filter)
	}
	if errA == nil {
		filter := bson.M{"conversation_id": convID, "sender_role": models.RoleADMIN}
		if errU == nil {
			filter["created_at"] = bson.M{"$gt": lastUser.CreatedAt}
		}
		unreadByUser, _ = msgCol.CountDocuments(ctx, filter)
	}
	update["unread_by_admin"] = unreadByAdmin
	update["unread_by_user"] = unreadByUser
	_ = adminUnread
	_, _ = database.GetCollection("conversations").UpdateOne(ctx, bson.M{"_id": convID}, bson.M{"$set": update})
}

func (cc *ChatController) GetConversations(c *gin.Context) {
	userID, _ := c.Get("user_id")
	roleVal, _ := c.Get("role")
	role, _ := roleVal.(models.Role)
	page, limit := paginationParams(c, 20, 100)

	ctx, cancel := chatCtx(c)
	defer cancel()

	filter := bson.M{}
	if role != models.RoleADMIN {
		uid, _ := userID.(primitive.ObjectID)
		// ensure legacy messages are attached to a conversation
		var user models.User
		if err := database.GetCollection("users").FindOne(ctx, bson.M{"_id": uid}).Decode(&user); err == nil {
			_, _ = cc.ensureConversation(ctx, uid, user)
		}
		filter["customer_id"] = uid
	} else {
		cc.migrateAllLegacy(ctx)
	}

	col := database.GetCollection("conversations")
	total, err := col.CountDocuments(ctx, filter)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch conversations"})
		return
	}
	cursor, err := col.Find(ctx, filter, findOptions(page, limit, bson.D{{Key: "last_message_at", Value: -1}}))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch conversations"})
		return
	}
	defer cursor.Close(ctx)
	convs := []models.Conversation{}
	if err := cursor.All(ctx, &convs); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to decode conversations"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"conversations": convs, "items": convs, "total": total, "page": page, "limit": limit, "total_pages": totalPages(total, limit)})
}

func (cc *ChatController) migrateAllLegacy(ctx context.Context) {
	// best-effort migration for legacy chat docs with no conversation_id
	col := database.GetCollection("chat")
	cursor, err := col.Find(ctx, bson.M{"$or": bson.A{
		bson.M{"conversation_id": bson.M{"$exists": false}},
		bson.M{"conversation_id": primitive.NilObjectID},
	}}, options.Find().SetProjection(bson.M{"sender_id": 1}))
	if err != nil {
		return
	}
	defer cursor.Close(ctx)
	seen := map[string]bool{}
	for cursor.Next(ctx) {
		var m struct {
			SenderID primitive.ObjectID `bson:"sender_id"`
		}
		if err := cursor.Decode(&m); err != nil {
			continue
		}
		id := m.SenderID.Hex()
		if seen[id] || m.SenderID.IsZero() {
			continue
		}
		seen[id] = true
		var user models.User
		if err := database.GetCollection("users").FindOne(ctx, bson.M{"_id": m.SenderID}).Decode(&user); err == nil {
			_, _ = cc.ensureConversation(ctx, m.SenderID, user)
		}
	}
}

func (cc *ChatController) CreateConversation(c *gin.Context) {
	userID, _ := c.Get("user_id")
	uid, _ := userID.(primitive.ObjectID)
	roleVal, _ := c.Get("role")
	role, _ := roleVal.(models.Role)
	if role == models.RoleADMIN {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Admin does not create customer conversations"})
		return
	}
	var req struct {
		Subject string `json:"subject"`
		Text    string `json:"text"`
	}
	_ = c.ShouldBindJSON(&req)

	ctx, cancel := chatCtx(c)
	defer cancel()
	var user models.User
	if err := database.GetCollection("users").FindOne(ctx, bson.M{"_id": uid}).Decode(&user); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		return
	}
	conv, err := cc.ensureConversation(ctx, uid, user)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create conversation"})
		return
	}
	if strings.TrimSpace(req.Subject) != "" {
		_, _ = database.GetCollection("conversations").UpdateOne(ctx, bson.M{"_id": conv.ID}, bson.M{"$set": bson.M{"subject": strings.TrimSpace(req.Subject), "updated_at": time.Now()}})
		conv.Subject = strings.TrimSpace(req.Subject)
	}
	if strings.TrimSpace(req.Text) != "" {
		_, _ = cc.addMessage(ctx, conv, uid, user.Name, user.Role, req.Text)
	}
	cc.refreshConversation(ctx, conv.ID)
	_ = database.GetCollection("conversations").FindOne(ctx, bson.M{"_id": conv.ID}).Decode(conv)
	c.JSON(http.StatusCreated, gin.H{"conversation": conv})
}

func (cc *ChatController) addMessage(ctx context.Context, conv *models.Conversation, senderID primitive.ObjectID, senderName string, senderRole models.Role, text string) (models.ChatMessage, error) {
	msg := models.ChatMessage{
		ID:             primitive.NewObjectID(),
		ConversationID: conv.ID,
		SenderID:       senderID,
		SenderName:     senderName,
		SenderRole:     senderRole,
		Text:           strings.TrimSpace(text),
		CreatedAt:      time.Now(),
	}
	_, err := database.GetCollection("chat").InsertOne(ctx, msg)
	if err == nil {
		cc.refreshConversation(ctx, conv.ID)
	}
	return msg, err
}

func (cc *ChatController) GetConversationMessages(c *gin.Context) {
	userID, _ := c.Get("user_id")
	roleVal, _ := c.Get("role")
	role, _ := roleVal.(models.Role)
	convID, ok := objectIDParam(c, "id")
	if !ok {
		return
	}
	page, limit := paginationParams(c, 50, 200)

	ctx, cancel := chatCtx(c)
	defer cancel()
	var conv models.Conversation
	if err := database.GetCollection("conversations").FindOne(ctx, bson.M{"_id": convID}).Decode(&conv); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Conversation not found"})
		return
	}
	uid, _ := userID.(primitive.ObjectID)
	if role != models.RoleADMIN && conv.CustomerID != uid {
		c.JSON(http.StatusForbidden, gin.H{"error": "Not authorized"})
		return
	}

	total, _ := database.GetCollection("chat").CountDocuments(ctx, bson.M{"conversation_id": convID})
	cursor, err := database.GetCollection("chat").Find(ctx, bson.M{"conversation_id": convID}, findOptions(page, limit, bson.D{{Key: "created_at", Value: 1}}))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch messages"})
		return
	}
	defer cursor.Close(ctx)
	msgs := []models.ChatMessage{}
	if err := cursor.All(ctx, &msgs); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to decode messages"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"messages": msgs, "items": msgs, "total": total, "page": page, "limit": limit, "total_pages": totalPages(total, limit), "conversation": conv})
}

func (cc *ChatController) SendConversationMessage(c *gin.Context) {
	userID, _ := c.Get("user_id")
	roleVal, _ := c.Get("role")
	role, _ := roleVal.(models.Role)
	uid, _ := userID.(primitive.ObjectID)
	convID, ok := objectIDParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Message cannot be empty"})
		return
	}
	text := clampLen(req.Text, MaxChatMessageLen)
	if strings.TrimSpace(text) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Message cannot be empty"})
		return
	}
	req.Text = text
	ctx, cancel := chatCtx(c)
	defer cancel()
	var conv models.Conversation
	if err := database.GetCollection("conversations").FindOne(ctx, bson.M{"_id": convID}).Decode(&conv); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Conversation not found"})
		return
	}
	if role != models.RoleADMIN && conv.CustomerID != uid {
		c.JSON(http.StatusForbidden, gin.H{"error": "Not authorized"})
		return
	}
	var sender models.User
	if err := database.GetCollection("users").FindOne(ctx, bson.M{"_id": uid}).Decode(&sender); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		return
	}
	msg, err := cc.addMessage(ctx, &conv, uid, sender.Name, role, req.Text)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save message"})
		return
	}
	c.JSON(http.StatusCreated, gin.H{"message": msg})
}

func (cc *ChatController) MarkConversationRead(c *gin.Context) {
	userID, _ := c.Get("user_id")
	roleVal, _ := c.Get("role")
	role, _ := roleVal.(models.Role)
	uid, _ := userID.(primitive.ObjectID)
	convID, ok := objectIDParam(c, "id")
	if !ok {
		return
	}
	ctx, cancel := chatCtx(c)
	defer cancel()
	var conv models.Conversation
	if err := database.GetCollection("conversations").FindOne(ctx, bson.M{"_id": convID}).Decode(&conv); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Conversation not found"})
		return
	}
	if role != models.RoleADMIN && conv.CustomerID != uid {
		c.JSON(http.StatusForbidden, gin.H{"error": "Not authorized"})
		return
	}
	field := "unread_by_user"
	if role == models.RoleADMIN {
		field = "unread_by_admin"
	}
	_, _ = database.GetCollection("conversations").UpdateOne(ctx, bson.M{"_id": convID}, bson.M{"$set": bson.M{field: 0, "updated_at": time.Now()}})
	c.JSON(http.StatusOK, gin.H{"message": "Conversation marked as read"})
}

func (cc *ChatController) UnreadCount(c *gin.Context) {
	roleVal, _ := c.Get("role")
	role, _ := roleVal.(models.Role)
	userID, _ := c.Get("user_id")
	uid, _ := userID.(primitive.ObjectID)
	ctx, cancel := chatCtx(c)
	defer cancel()
	filter := bson.M{}
	field := "unread_by_user"
	if role == models.RoleADMIN {
		field = "unread_by_admin"
		cc.migrateAllLegacy(ctx)
	} else {
		filter["customer_id"] = uid
	}
	filter[field] = bson.M{"$gt": 0}
	count, _ := database.GetCollection("conversations").CountDocuments(ctx, filter)
	// also return total unread messages
	pipeline := mongo.Pipeline{
		bson.D{{Key: "$match", Value: filter}},
		bson.D{{Key: "$group", Value: bson.D{{Key: "_id", Value: nil}, {Key: "total", Value: bson.D{{Key: "$sum", Value: "$" + field}}}}}},
	}
	cur, err := database.GetCollection("conversations").Aggregate(ctx, pipeline)
	totalUnread := int64(0)
	if err == nil {
		defer cur.Close(ctx)
		var res []struct {
			Total int64 `bson:"total"`
		}
		if cur.All(ctx, &res) == nil && len(res) > 0 {
			totalUnread = res[0].Total
		}
	}
	c.JSON(http.StatusOK, gin.H{"unread_conversations": count, "unread_messages": totalUnread})
}

// Legacy compatibility endpoints
func (cc *ChatController) GetMessages(c *gin.Context) {
	userID, _ := c.Get("user_id")
	roleVal, _ := c.Get("role")
	role, _ := roleVal.(models.Role)
	uid, _ := userID.(primitive.ObjectID)
	ctx, cancel := chatCtx(c)
	defer cancel()

	if role == models.RoleADMIN {
		cc.migrateAllLegacy(ctx)
		cursor, err := database.GetCollection("chat").Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{Key: "created_at", Value: 1}}).SetLimit(500))
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch messages"})
			return
		}
		defer cursor.Close(ctx)
		msgs := []models.ChatMessage{}
		_ = cursor.All(ctx, &msgs)
		// attach pseudo reply for UI compatibility? not needed; admin UI will use conversations.
		c.JSON(http.StatusOK, gin.H{"messages": msgs})
		return
	}

	var user models.User
	if err := database.GetCollection("users").FindOne(ctx, bson.M{"_id": uid}).Decode(&user); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		return
	}
	conv, err := cc.ensureConversation(ctx, uid, user)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch messages"})
		return
	}
	cursor, err := database.GetCollection("chat").Find(ctx, bson.M{"conversation_id": conv.ID}, options.Find().SetSort(bson.D{{Key: "created_at", Value: 1}}).SetLimit(500))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch messages"})
		return
	}
	defer cursor.Close(ctx)
	msgs := []models.ChatMessage{}
	_ = cursor.All(ctx, &msgs)
	c.JSON(http.StatusOK, gin.H{"messages": msgs, "conversation": conv})
}

func (cc *ChatController) SendMessage(c *gin.Context) {
	userID, _ := c.Get("user_id")
	roleVal, _ := c.Get("role")
	role, _ := roleVal.(models.Role)
	uid, _ := userID.(primitive.ObjectID)
	if role == models.RoleADMIN {
		c.JSON(http.StatusForbidden, gin.H{"error": "Admins can only reply"})
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid message"})
		return
	}
	text := clampLen(req.Text, MaxChatMessageLen)
	if strings.TrimSpace(text) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid message"})
		return
	}
	req.Text = text
	ctx, cancel := chatCtx(c)
	defer cancel()
	var user models.User
	if err := database.GetCollection("users").FindOne(ctx, bson.M{"_id": uid}).Decode(&user); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		return
	}
	conv, err := cc.ensureConversation(ctx, uid, user)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save message"})
		return
	}
	msg, err := cc.addMessage(ctx, conv, uid, user.Name, role, req.Text)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save message"})
		return
	}
	c.JSON(http.StatusCreated, gin.H{"message": msg, "conversation_id": conv.ID.Hex()})
}

func (cc *ChatController) ReplyMessage(c *gin.Context) {
	// legacy: reply to a message - convert to conversation message
	userID, _ := c.Get("user_id")
	uid, _ := userID.(primitive.ObjectID)
	roleVal, _ := c.Get("role")
	role, _ := roleVal.(models.Role)
	if role != models.RoleADMIN {
		c.JSON(http.StatusForbidden, gin.H{"error": "Only admin can reply"})
		return
	}
	msgID, ok := objectIDParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid reply"})
		return
	}
	text := clampLen(req.Text, MaxChatMessageLen)
	if strings.TrimSpace(text) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid reply"})
		return
	}
	req.Text = text
	ctx, cancel := chatCtx(c)
	defer cancel()
	var target models.ChatMessage
	if err := database.GetCollection("chat").FindOne(ctx, bson.M{"_id": msgID}).Decode(&target); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Message not found"})
		return
	}
	convID := target.ConversationID
	if convID.IsZero() {
		var user models.User
		if err := database.GetCollection("users").FindOne(ctx, bson.M{"_id": target.SenderID}).Decode(&user); err == nil {
			conv, err := cc.ensureConversation(ctx, target.SenderID, user)
			if err == nil {
				convID = conv.ID
			}
		}
	}
	if convID.IsZero() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Conversation not found for message"})
		return
	}
	var conv models.Conversation
	if err := database.GetCollection("conversations").FindOne(ctx, bson.M{"_id": convID}).Decode(&conv); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Conversation not found"})
		return
	}
	var admin models.User
	_ = database.GetCollection("users").FindOne(ctx, bson.M{"_id": uid}).Decode(&admin)
	name := admin.Name
	if name == "" {
		name = "Soporte Huasteca"
	}
	msg, err := cc.addMessage(ctx, &conv, uid, name, models.RoleADMIN, req.Text)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save reply"})
		return
	}
	// mark legacy replied for compatibility
	_, _ = database.GetCollection("chat").UpdateOne(ctx, bson.M{"_id": msgID}, bson.M{"$set": bson.M{"reply": strings.TrimSpace(req.Text), "replied_at": msg.CreatedAt}})
	c.JSON(http.StatusOK, gin.H{"message": msg})
}
