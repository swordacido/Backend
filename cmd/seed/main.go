package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo/gridfs"
	"go.mongodb.org/mongo-driver/mongo/options"

	"huasteca-backend/internal/config"
	"huasteca-backend/internal/database"
	"huasteca-backend/internal/models"
)

type seedProduct struct {
	Nombre      string
	Descripcion string
	Precio      float64
	Stock       int
	Categoria   string
	Prompts     [2]string
}

func main() {
	cfg := config.LoadConfig()
	if err := database.Connect(cfg.GetMongoURI()); err != nil {
		log.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = database.Disconnect(ctx)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	vendorID, err := findOrCreateVendor(ctx)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("Using vendor %s", vendorID.Hex())

	if err := os.MkdirAll("./public/uploads", 0755); err != nil {
		log.Fatal(err)
	}

	products := seedProducts()
	client := &http.Client{Timeout: 60 * time.Second}
	created, skipped, imgErrs := 0, 0, 0
	usedURLs := map[string]bool{}

	for i, p := range products {
		var existing models.Product
		err := database.GetCollection("products").FindOne(ctx, bson.M{"nombre": p.Nombre}).Decode(&existing)
		if err == nil {
			if len(existing.Imagenes) >= 2 {
				skipped++
				continue
			}
			// remove incomplete seed product
			_, _ = database.GetCollection("products").DeleteOne(ctx, bson.M{"_id": existing.ID})
			log.Printf("[%d/%d] removed incomplete: %s", i+1, len(products), p.Nombre)
		}

		var images []string
		queries := categoryQueries(p.Nombre, p.Categoria)
		// pick 2 different query families
		q1 := queries[0]
		q2 := queries[1]
		if len(queries) > 2 { q2 = queries[2] }
		for j, q := range []string{q1, q2} {
			fname, err := downloadImageWithQuery(ctx, client, q, fmt.Sprintf("seed_%03d_%d", i+1, j+1), usedURLs)
			if err != nil {
				log.Printf("[%d/%d] image error %s: %v", i+1, len(products), p.Nombre, err)
				imgErrs++
				continue
			}
			images = append(images, "/uploads/"+fname)
		}
		if len(images) < 2 {
			log.Printf("[%d/%d] skip needs 2 images: %s (got %d)", i+1, len(products), p.Nombre, len(images))
			// cleanup local files for partial
			for _, img := range images {
				_ = os.Remove(filepath.Join("./public", img))
			}
			continue
		}

		now := time.Now()
		doc := models.Product{
			ID:          primitive.NewObjectID(),
			Nombre:      p.Nombre,
			Descripcion: p.Descripcion,
			Precio:      p.Precio,
			Stock:       p.Stock,
			Categoria:   p.Categoria,
			ImagenURL:   images[0],
			Imagenes:    images,
			VendedorID:  vendorID,
			Activo:      true,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		if _, err := database.GetCollection("products").InsertOne(ctx, doc); err != nil {
			log.Printf("[%d/%d] insert error %s: %v", i+1, len(products), p.Nombre, err)
			continue
		}
		created++
		log.Printf("[%d/%d] created: %s (%d imgs)", i+1, len(products), p.Nombre, len(images))
	}

	log.Printf("Done. created=%d skipped=%d imageErrors=%d", created, skipped, imgErrs)
}

func findOrCreateVendor(ctx context.Context) (primitive.ObjectID, error) {
	col := database.GetCollection("users")
	var u models.User
	err := col.FindOne(ctx, bson.M{"role": bson.M{"$in": []models.Role{models.RoleVENDEDOR, models.RoleADMIN}}}, options.FindOne().SetSort(bson.D{{Key: "created_at", Value: 1}})).Decode(&u)
	if err == nil {
		return u.ID, nil
	}
	now := time.Now()
	u = models.User{ID: primitive.NewObjectID(), Email: "seed-vendor@huasteca.local", Name: "Vendedor Huasteca", Role: models.RoleVENDEDOR, CreatedAt: now, UpdatedAt: now, EmailVerified: true}
	_, err = col.InsertOne(ctx, u)
	return u.ID, err
}

type ovResp struct {
	Results []struct {
		URL string `json:"url"`
	} `json:"results"`
}

func searchOpenverse(ctx context.Context, client *http.Client, query string, page int) ([]string, error) {
	u := fmt.Sprintf("https://api.openverse.org/v1/images/?q=%s&license_type=commercial&page_size=20&page=%d", url.QueryEscape(query), page)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	req.Header.Set("User-Agent", "HuastecaSeed/1.0")
	resp, err := client.Do(req)
	if err != nil { return nil, err }
	defer resp.Body.Close()
	if resp.StatusCode != 200 { b, _ := io.ReadAll(io.LimitReader(resp.Body, 512)); return nil, fmt.Errorf("openverse %d: %s", resp.StatusCode, string(b)) }
	var out ovResp
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil { return nil, err }
	urls := make([]string, 0, len(out.Results))
	for _, r := range out.Results {
		if strings.HasPrefix(r.URL, "http") { urls = append(urls, r.URL) }
	}
	return urls, nil
}

func categoryQueries(nombre, categoria string) []string {
	n := strings.ToLower(nombre)
	c := strings.ToLower(categoria)
	var qs []string
	// specific keyword mappings
	mappings := map[string][]string{
		"alebrije": {"alebrije mexican folk art", "mexican wood carving colorful"},
		"talavera": {"talavera pottery mexico", "mexican ceramic talavera"},
		"máscara": {"mexican wooden mask folk art", "mexican mask handcrafted"},
		"mascara": {"mexican wooden mask folk art", "mexican mask handcrafted"},
		"cesta": {"woven basket handmade", "mexican palm basket"},
		"rebozo": {"rebozo mexican textile", "mexican woven shawl"},
		"árbol": {"tree of life mexican pottery", "mexican clay sculpture tree"},
		"arbol": {"tree of life mexican pottery", "mexican clay sculpture tree"},
		"huipil": {"huipil mexican embroidered", "mexican embroidery textile"},
		"molcajete": {"molcajete volcanic stone", "mexican mortar pestle stone"},
		"sarape": {"serape mexican blanket", "mexican woven blanket colorful"},
		"catrina": {"catrina mexican folk art", "day of dead catrina figurine"},
		"sombrero": {"mexican straw hat", "sombrero mexican hat"},
		"guayabera": {"guayabera shirt", "mexican linen shirt"},
		"huarache": {"huarache sandals leather", "mexican leather sandals"},
		"blusa": {"mexican embroidered blouse", "embroidered blouse traditional"},
		"vestido": {"mexican embroidered dress", "traditional mexican dress"},
		"poncho": {"mexican poncho wool", "poncho traditional textile"},
		"camisa": {"mexican shirt embroidered", "cotton embroidered shirt"},
		"falda": {"mexican embroidered skirt", "traditional mexican skirt"},
		"pantalón": {"linen pants clothing", "embroidered pants"},
		"pantalon": {"linen pants clothing", "embroidered pants"},
		"chaleco": {"embroidered vest mexican", "traditional vest textile"},
		"faja": {"woven belt mexican textile", "handwoven belt"},
		"chamarra": {"embroidered denim jacket", "mexican embroidered jacket"},
		"playera": {"mexican graphic t-shirt", "printed cotton tshirt"},
		"sandalia": {"leather sandals handmade", "artisan sandals"},
		"pañuelo": {"silk scarf colorful", "printed scarf textile"},
		"panuelo": {"silk scarf colorful", "printed scarf textile"},
		"licuadora": {"blender kitchen appliance", "electric blender"},
		"cafetera": {"coffee maker appliance", "coffee machine kitchen"},
		"tostador": {"toaster kitchen appliance", "electric toaster"},
		"microondas": {"microwave oven kitchen", "microwave appliance"},
		"batidora": {"mixer kitchen appliance", "electric mixer"},
		"freidora": {"air fryer appliance", "air fryer kitchen"},
		"extractor": {"juicer kitchen appliance", "juice extractor"},
		"plancha": {"steam iron appliance", "clothes iron"},
		"ventilador": {"electric fan appliance", "tower fan home"},
		"aspiradora": {"vacuum cleaner appliance", "vacuum cleaner home"},
		"arrocera": {"rice cooker appliance", "electric rice cooker"},
		"hervidor": {"electric kettle appliance", "water kettle stainless"},
		"sandwichera": {"sandwich maker appliance", "panini press"},
		"procesador": {"food processor appliance", "food processor kitchen"},
		"waflera": {"waffle maker appliance", "waffle iron kitchen"},
		"calentador": {"space heater appliance", "ceramic heater home"},
		"exprimidor": {"citrus juicer appliance", "electric citrus juicer"},
		"parrilla": {"electric grill appliance", "indoor grill kitchen"},
		"humidificador": {"humidifier appliance", "air humidifier home"},
		"báscula": {"kitchen scale digital", "digital food scale"},
		"bascula": {"kitchen scale digital", "digital food scale"},
		"refrigerador": {"mini fridge portable", "small refrigerator"},
		"molino": {"coffee grinder appliance", "electric coffee grinder"},
		"olla": {"slow cooker appliance", "electric slow cooker"},
		"deshidratador": {"food dehydrator appliance", "dehydrator kitchen"},
		"taza": {"mexican pottery mug", "talavera cup"},
		"canasta": {"woven basket handmade", "artisan basket"},
		"servilleta": {"embroidered napkins textile", "cloth napkins handmade"},
		"cojín": {"embroidered pillow mexican", "decorative cushion"},
		"cojin": {"embroidered pillow mexican", "decorative cushion"},
		"bolsa": {"handmade textile bag", "embroidered tote bag"},
		"mantel": {"embroidered tablecloth", "mexican tablecloth textile"},
		"portavasos": {"talavera coasters ceramic", "ceramic coasters"},
		"lámpara": {"handmade paper lamp", "artisan lamp decorative"},
		"lampara": {"handmade paper lamp", "artisan lamp decorative"},
		"tapete": {"woven rug mexican", "handwoven rug textile"},
		"jarra": {"blown glass pitcher", "glass drinkware set"},
		"morral": {"embroidered crossbody bag", "mexican textile bag"},
		"espejo": {"decorative mirror talavera", "mexican ceramic mirror"},
		"vaso": {"handmade tumbler cup", "artisan drinkware"},
		"copalera": {"copal incense burner clay", "mexican incense burner"},
		"maraca": {"wooden maracas painted", "mexican maracas"},
		"nacimiento": {"nativity scene clay mexican", "clay nativity figurines"},
		"portarretrato": {"talavera picture frame", "decorative photo frame"},
		"muñeca": {"mexican rag doll handmade", "traditional rag doll"},
		"muneca": {"mexican rag doll handmade", "traditional rag doll"},
	}
	for k, v := range mappings {
		if strings.Contains(n, k) {
			qs = append(qs, v...)
			break
		}
	}
	if c == "artesanías" || c == "artesanias" { qs = append(qs, "mexican handicraft folk art", "mexican artisan craft") }
	if c == "ropa" { qs = append(qs, "mexican traditional clothing", "embroidered mexican garment") }
	if c == "electrodomésticos" || c == "electrodomesticos" { qs = append(qs, "kitchen appliance product", "home appliance") }
	if c == "ofertas" { qs = append(qs, "mexican product handmade", "kitchen appliance product") }
	qs = append(qs, n)
	// dedupe
	seen := map[string]bool{}
	out := []string{}
	for _, q := range qs { q=strings.TrimSpace(q); if q!="" && !seen[q]{seen[q]=true; out=append(out,q)} }
	return out
}

func downloadImageWithQuery(ctx context.Context, client *http.Client, query, base string, used map[string]bool) (string, error) {
	fallbacks := []string{query, "mexican handicraft", "product photo"}
	seenQ := map[string]bool{}
	for _, q := range fallbacks {
		q = strings.TrimSpace(q)
		if q == "" || seenQ[q] { continue }
		seenQ[q] = true
		for page := 1; page <= 3; page++ {
			urls, err := searchOpenverse(ctx, client, q, page)
			if err != nil { time.Sleep(1 * time.Second); continue }
			for _, imgURL := range urls {
				if used[imgURL] { continue }
				fname, err := downloadFromURL(ctx, client, imgURL, base)
				if err != nil { continue }
				used[imgURL] = true
				return fname, nil
			}
			time.Sleep(300 * time.Millisecond)
		}
	}
	return "", fmt.Errorf("no image found for %q", query)
}

func downloadFromURL(ctx context.Context, client *http.Client, imgURL, base string) (string, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, imgURL, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 HuastecaSeed/1.0")
	resp, err := client.Do(req)
	if err != nil { return "", err }
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	resp.Body.Close()
	if err != nil { return "", err }
	ct := resp.Header.Get("Content-Type")
	if resp.StatusCode != 200 || !strings.Contains(ct, "image") || len(data) < 5000 {
		return "", fmt.Errorf("status=%d ct=%s len=%d", resp.StatusCode, ct, len(data))
	}
	ext := ".jpg"
	if strings.Contains(ct, "png") { ext = ".png" } else if strings.Contains(ct, "webp") { ext = ".webp" }
	fname := fmt.Sprintf("%s_%s%s", base, randHex(6), ext)
	localPath := filepath.Join("./public/uploads", fname)
	if err := os.WriteFile(localPath, data, 0644); err != nil { return "", err }
	_ = saveToGridFS(ctx, fname, data, ct)
	return fname, nil
}

func saveToGridFS(ctx context.Context, filename string, data []byte, contentType string) error {
	bucket, err := gridfs.NewBucket(database.DB, options.GridFSBucket().SetName("uploads"))
	if err != nil { return err }
	// remove existing same name
	_ = bucket
	// simple upload
	us, err := bucket.OpenUploadStream(filename, options.GridFSUpload().SetMetadata(bson.M{"content_type": contentType}))
	if err != nil { return err }
	defer us.Close()
	_, err = us.Write(data)
	return err
}

func randHex(n int) string { b := make([]byte, n); _, _ = rand.Read(b); return hex.EncodeToString(b) }

func seedProducts() []seedProduct {
	return []seedProduct{
		// Artesanías
		{"Alebrije de Jaguar Oaxaqueño", "Alebrije tallado en madera de copal y pintado a mano con colores vibrantes y patrones zapotecas.", 850, 12, "Artesanías", [2]string{"colorful mexican alebrije jaguar wood carving hand painted oaxaca folk art", "mexican alebrije jaguar sculpture detail hand painted patterns studio photo"}},
		{"Talavera Poblana Jarrón Azul", "Jarrón de talavera poblana auténtica con esmalte azul cobalto y detalles florales tradicionales.", 1200, 8, "Artesanías", [2]string{"mexican talavera pottery blue white vase traditional puebla ceramic", "talavera poblana vase closeup blue floral pattern ceramic craftsmanship"}},
		{"Máscara de Madera Huasteca", "Máscara ceremonial tallada en madera por artesanos de la Huasteca, con acabados naturales.", 650, 15, "Artesanías", [2]string{"mexican huasteca wooden ceremonial mask hand carved folk art", "hand carved wooden mask mexican indigenous art detail texture"}},
		{"Cesta de Palma Tejida", "Cesta artesanal tejida a mano con palma natural, ideal para decoración o almacenamiento.", 320, 25, "Artesanías", [2]string{"handwoven palm basket mexican artisan craft natural fiber", "woven palm basket texture detail handmade mexican craft"}},
		{"Rebozo de Tenancingo", "Rebozo tradicional tejido en telar de pedal con flecos anudados a mano.", 980, 10, "Artesanías", [2]string{"mexican rebozo shawl traditional handwoven textile tenancingo", "rebozo textile closeup handwoven fringe mexican artisan"}},
		{"Árbol de la Vida de Metepec", "Escultura de barro policromado con figuras tradicionales del árbol de la vida.", 1500, 6, "Artesanías", [2]string{"mexican tree of life clay sculpture metepec colorful folk art", "arbol de la vida ceramic sculpture detail colorful mexican pottery"}},
		{"Huipil Bordado a Mano", "Huipil tradicional con bordado floral multicolor hecho a mano por artesanas indígenas.", 1350, 9, "Artesanías", [2]string{"mexican huipil embroidered blouse traditional floral hand embroidery", "huipil embroidery closeup colorful flowers handmade mexican textile"}},
		{"Molcajete de Piedra Volcánica", "Molcajete artesanal de piedra volcánica con tejolote, perfecto para salsas tradicionales.", 780, 18, "Artesanías", [2]string{"mexican molcajete volcanic stone mortar pestle traditional kitchen", "molcajete stone texture detail traditional mexican cooking tool"}},
		{"Sarape de Saltillo", "Sarape tejido con lana de colores vivos, diseño tradicional del norte de México.", 1100, 11, "Artesanías", [2]string{"mexican sarape blanket colorful striped wool traditional saltillo", "sarape textile closeup colorful woven pattern mexican craft"}},
		{"Catrina de Barro Decorada", "Figura de Catrina en barro pintada a mano, icono del arte popular mexicano.", 560, 20, "Artesanías", [2]string{"mexican catrina clay figurine day of dead hand painted folk art", "catrina figurine detail painted face mexican traditional craft"}},
		{"Sombrero de Palma Huasteco", "Sombrero tradicional de palma tejido a mano en la región huasteca.", 420, 30, "Artesanías", [2]string{"mexican palm straw hat huasteco traditional handwoven", "palm hat weave detail handmade mexican artisan hat"}},
		{"Blusa Bordada Otomí", "Blusa de algodón con bordado otomí de tenangos multicolores.", 890, 14, "Ropa", [2]string{"mexican otomi embroidered blouse colorful tenango textile", "otomi embroidery closeup colorful animals flowers handmade"}},
		{"Plato Decorativo de Olinalá", "Plato de madera laqueada de Olinalá con diseño floral dorado.", 740, 10, "Artesanías", [2]string{"mexican olinala lacquered wooden plate gold floral design", "olinala lacquerware detail gold pattern mexican folk art"}},
		{"Guayabera Yucateca Blanca", "Guayabera tradicional de lino con alforzas y bordado fino, fresca y elegante.", 1150, 16, "Ropa", [2]string{"white guayabera shirt mexican traditional linen elegant clothing", "guayabera shirt embroidery detail pleats linen fabric"}},
		{"Alebrije Colibrí Multicolor", "Figura de colibrí en madera de copal con pintura acrílica detallada.", 620, 13, "Artesanías", [2]string{"mexican alebrije hummingbird colorful wood carving folk art", "alebrije hummingbird detail painted wings mexican craft"}},
		{"Tapete de Lana Teotitlán", "Tapete tejido en telar de pedal con lana teñida con tintes naturales.", 2200, 5, "Artesanías", [2]string{"mexican zapotec wool rug handwoven teotitlan natural dyes", "oaxacan wool rug geometric pattern closeup handwoven textile"}},
		{"Aretes de Filigrana de Plata", "Aretes artesanales de filigrana de plata elaborados a mano en Taxco.", 950, 22, "Artesanías", [2]string{"mexican silver filigree earrings taxco handmade jewelry", "silver filigree earring detail intricate handmade mexican jewelry"}},
		{"Bolsa de Ixtle Natural", "Bolsa ecológica tejida con fibra de ixtle, resistente y artesanal.", 380, 28, "Artesanías", [2]string{"mexican ixtle natural fiber bag handmade eco friendly", "ixtle fiber bag texture detail woven natural mexican craft"}},
		{"Caja de Olinalá con Flores", "Caja decorativa de madera laqueada con motivos florales tradicionales.", 690, 12, "Artesanías", [2]string{"mexican olinala lacquered box floral design hand painted", "olinala wooden box detail lacquer art mexican craft"}},
		{"Figura de Perro Xoloitzcuintle", "Escultura de barro negro representando al xoloitzcuintle, arte tradicional mexicano.", 540, 17, "Artesanías", [2]string{"mexican xoloitzcuintle dog black clay sculpture folk art", "barro negro xolo dog figurine detail mexican pottery"}},
		// Ropa
		{"Vestido Bordado Chiapaneco", "Vestido tradicional con bordado floral de Chiapas, algodón ligero y cómodo.", 1450, 8, "Ropa", [2]string{"mexican chiapas embroidered dress colorful floral traditional", "chiapaneco dress embroidery detail handmade flowers textile"}},
		{"Poncho de Lana Mexicano", "Poncho grueso de lana con patrones geométricos, ideal para clima fresco.", 980, 14, "Ropa", [2]string{"mexican wool poncho geometric pattern traditional clothing", "poncho textile weave detail warm mexican garment"}},
		{"Camisa de Manta Bordada", "Camisa de manta con bordado artesanal en pecho y mangas.", 720, 20, "Ropa", [2]string{"mexican manta cotton shirt handmade embroidery traditional", "embroidered cotton shirt detail chest mexican artisan clothing"}},
		{"Falda Tradicional de Vuelo", "Falda amplia con bordado colorido, inspirada en trajes regionales mexicanos.", 860, 12, "Ropa", [2]string{"mexican traditional embroidered skirt colorful folk costume", "embroidered skirt fabric detail floral mexican textile"}},
		{"Huaraches de Piel Artesanales", "Huaraches tejidos a mano con piel genuina, cómodos y duraderos.", 650, 25, "Ropa", [2]string{"mexican leather huarache sandals handmade traditional footwear", "huarache sandal weave detail leather craftsmanship mexico"}},
		{"Rebozo Chalina Fina", "Rebozo ligero tipo chalina con acabado fino para uso diario o elegante.", 590, 18, "Ropa", [2]string{"mexican fine rebozo shawl elegant lightweight textile", "rebozo fabric detail soft woven mexican accessory"}},
		{"Camisa Guayabera Azul Cielo", "Guayabera fresca de algodón con bordado sutil, corte clásico.", 1050, 15, "Ropa", [2]string{"light blue guayabera shirt mexican cotton classic style", "guayabera button detail embroidery cotton fabric"}},
		{"Blusa Campesina Blanca", "Blusa campesina con bordado floral y manga amplia, estilo tradicional.", 480, 22, "Ropa", [2]string{"white mexican peasant blouse floral embroidery traditional", "peasant blouse sleeve embroidery detail handmade mexican"}},
		{"Pantalón de Lino Natural", "Pantalón cómodo de lino natural, ideal para clima cálido.", 790, 16, "Ropa", [2]string{"natural linen pants casual comfortable mexican style clothing", "linen fabric texture detail beige pants garment"}},
		{"Chaleco Bordado Artesanal", "Chaleco con bordado frontal hecho a mano, pieza única de diseño mexicano.", 920, 10, "Ropa", [2]string{"mexican embroidered vest handmade traditional folk clothing", "embroidered vest detail colorful thread handmade mexico"}},
		{"Quexquémitl Tradicional", "Prenda tradicional triangular tejida y bordada, herencia textil mexicana.", 880, 9, "Ropa", [2]string{"mexican quexquemitl traditional woven garment indigenous textile", "quexquemitl textile pattern detail handwoven mexican"}},
		{"Faja Artesanal de Telar", "Faja tejida en telar de cintura con patrones tradicionales coloridos.", 260, 35, "Ropa", [2]string{"mexican woven belt traditional backstrap loom textile colorful", "handwoven belt pattern detail mexican artisan textile"}},
		{"Sombrero Charro de Fieltro", "Sombrero charro de fieltro con bordado decorativo, elegante y tradicional.", 1600, 7, "Ropa", [2]string{"mexican charro hat felt embroidered traditional elegant", "charro sombrero detail embroidery felt mexican craftsmanship"}},
		{"Blusa de Lino con Encaje", "Blusa ligera de lino con detalles de encaje artesanal.", 670, 19, "Ropa", [2]string{"linen blouse lace detail mexican artisan women clothing", "white linen blouse closeup lace handmade elegant"}},
		{"Kimono Mexicano Bordado", "Capa tipo kimono con bordado inspirado en flora mexicana.", 1250, 8, "Ropa", [2]string{"mexican embroidered kimono cardigan floral colorful boho", "embroidered kimono detail flowers handmade mexican fashion"}},
		{"Playera con Estampado Huasteco", "Playera de algodón con estampado artístico inspirado en la Huasteca.", 350, 40, "Ropa", [2]string{"mexican huasteca graphic t-shirt cotton colorful art print", "printed t-shirt detail huastec inspired design mexico"}},
		{"Sandalias de Ixtle y Piel", "Sandalias artesanales con suela cómoda y tiras de piel tejida.", 580, 21, "Ropa", [2]string{"mexican artisan sandals leather woven comfortable footwear", "handmade sandal detail leather weaving mexican craft"}},
		{"Vestido de Algodón Oaxaqueño", "Vestido fresco de algodón con bordado oaxaqueño en cuello y mangas.", 1320, 11, "Ropa", [2]string{"oaxacan embroidered cotton dress mexican traditional handmade", "oaxacan dress embroidery neckline detail colorful flowers"}},
		{"Camisa Lino Hombre Natural", "Camisa de lino para hombre, corte relajado y fresco para clima cálido.", 840, 17, "Ropa", [2]string{"men natural linen shirt relaxed fit mexican casual style", "linen shirt fabric detail buttons natural beige menswear"}},
		{"Pañuelo de Seda Artesanal", "Pañuelo de seda con diseño estampado inspirado en arte mexicano.", 450, 24, "Ropa", [2]string{"mexican silk scarf colorful art print artisan accessory", "silk scarf pattern detail vibrant mexican design"}},
		{"Chamarra de Mezclilla Bordada", "Chamarra de mezclilla con bordado floral mexicano en espalda.", 1450, 9, "Ropa", [2]string{"denim jacket mexican floral embroidery back colorful fashion", "embroidered denim jacket detail flowers handmade mexico"}},
		{"Falda Larga de Manta", "Falda larga de manta con bordado en el ruedo, cómoda y artesanal.", 760, 13, "Ropa", [2]string{"long mexican cotton skirt embroidered hem traditional clothing", "manta skirt embroidery detail handmade mexican artisan"}},
		{"Huipil Moderno Corto", "Huipil corto de diseño contemporáneo con bordado tradicional.", 990, 10, "Ropa", [2]string{"modern short huipil mexican embroidered contemporary fashion", "huipil top embroidery detail colorful modern mexican"}},
		{"Pantalón Bordado de Lino", "Pantalón de lino con detalles bordados en tobillos, estilo bohemio mexicano.", 890, 12, "Ropa", [2]string{"linen pants embroidered ankle mexican boho style clothing", "embroidered pants hem detail handmade mexican fashion"}},
		{"Camisa Bordada para Niño", "Camisa infantil de algodón con bordado tradicional mexicano.", 420, 26, "Ropa", [2]string{"mexican embroidered kids cotton shirt traditional colorful", "kids shirt embroidery detail handmade mexican clothing"}},
		// Electrodomésticos
		{"Licuadora de Alta Potencia 1200W", "Licuadora con vaso de vidrio, 1200W y 6 velocidades para smoothies y salsas.", 1890, 20, "Electrodomésticos", [2]string{"modern high power blender glass jar kitchen appliance product photo", "blender kitchen appliance closeup buttons glass jar stainless steel"}},
		{"Cafetera de Goteo Programable", "Cafetera de 12 tazas con temporizador programable y jarra térmica.", 1450, 18, "Electrodomésticos", [2]string{"programmable drip coffee maker 12 cup thermal carafe kitchen appliance", "coffee maker detail control panel thermal pot modern kitchen"}},
		{"Tostador de Acero Inoxidable", "Tostador de 2 rebanadas con 7 niveles de tostado y bandeja recogemigas.", 790, 25, "Electrodomésticos", [2]string{"stainless steel 2 slice toaster kitchen appliance modern", "toaster detail slots lever stainless steel kitchen product"}},
		{"Horno de Microondas 1.1 cu ft", "Microondas con 10 niveles de potencia, descongelado rápido y plato giratorio.", 2350, 14, "Electrodomésticos", [2]string{"microwave oven 1.1 cubic feet kitchen appliance modern white", "microwave oven control panel detail digital display kitchen"}},
		{"Batidora de Pedestal 5L", "Batidora de pedestal con tazón de 5 litros y 10 velocidades para repostería.", 3200, 10, "Electrodomésticos", [2]string{"stand mixer 5 liter bowl kitchen appliance baking red", "stand mixer detail whisk attachment stainless steel bowl"}},
		{"Freidora de Aire 4L", "Freidora de aire con capacidad de 4 litros, cocción saludable con poco aceite.", 2100, 22, "Electrodomésticos", [2]string{"air fryer 4 liter digital kitchen appliance healthy cooking", "air fryer basket detail digital touchscreen kitchen appliance"}},
		{"Extractor de Jugos Lento", "Extractor de prensado en frío que conserva nutrientes y sabor natural.", 2650, 12, "Electrodomésticos", [2]string{"slow cold press juicer kitchen appliance healthy juice extractor", "juicer detail auger cold press stainless steel appliance"}},
		{"Plancha de Vapor Cerámica", "Plancha con suela cerámica, vapor vertical y sistema anti goteo.", 680, 30, "Electrodomésticos", [2]string{"ceramic steam iron household appliance modern blue", "steam iron soleplate ceramic detail closeup appliance"}},
		{"Ventilador de Torre Oscilante", "Ventilador de torre con control remoto, 3 velocidades y temporizador.", 1550, 16, "Electrodomésticos", [2]string{"oscillating tower fan remote control modern home appliance", "tower fan detail vents remote control sleek design"}},
		{"Aspiradora Ciclónica sin Bolsa", "Aspiradora potente con tecnología ciclónica y filtro HEPA lavable.", 2890, 11, "Electrodomésticos", [2]string{"bagless cyclone vacuum cleaner HEPA filter home appliance", "vacuum cleaner detail cyclone chamber modern design"}},
		{"Arrocera Eléctrica 1.8L", "Arrocera con función de mantener caliente y olla antiadherente.", 750, 24, "Electrodomésticos", [2]string{"electric rice cooker 1.8 liter kitchen appliance white", "rice cooker open lid nonstick pot detail kitchen appliance"}},
		{"Hervidor Eléctrico de Acero", "Hervidor de 1.7L con apagado automático y base giratoria 360°.", 620, 28, "Electrodomésticos", [2]string{"stainless steel electric kettle 1.7 liter modern kitchen", "electric kettle detail spout handle stainless steel appliance"}},
		{"Sandwichera Antiadherente", "Sandwichera para 2 sandwiches con placas antiadherentes y luz indicadora.", 540, 26, "Electrodomésticos", [2]string{"electric sandwich maker nonstick plates kitchen appliance", "sandwich press closed detail indicator light compact appliance"}},
		{"Procesador de Alimentos 8 Tazas", "Procesador con discos para rebanar, rallar y cuchilla multiusos.", 2450, 13, "Electrodomésticos", [2]string{"food processor 8 cup kitchen appliance slicing shredding", "food processor bowl blade attachment detail kitchen"}},
		{"Waflera Antiadherente", "Waflera con placas profundas antiadherentes para waffles crujientes.", 690, 20, "Electrodomésticos", [2]string{"waffle maker nonstick deep plates kitchen appliance breakfast", "waffle maker open plates detail grid pattern appliance"}},
		{"Calentador de Ambiente Cerámico", "Calentador portátil con termostato ajustable y protección contra sobrecalentamiento.", 980, 15, "Electrodomésticos", [2]string{"portable ceramic space heater thermostat home appliance", "space heater grill detail control knob modern design"}},
		{"Exprimidor de Cítricos Eléctrico", "Exprimidor automático para naranjas y limones, fácil de limpiar.", 460, 32, "Electrodomésticos", [2]string{"electric citrus juicer orange lemon kitchen appliance", "citrus juicer cone detail stainless steel kitchen tool"}},
		{"Parrilla Eléctrica de Mesa", "Parrilla eléctrica antiadherente para asar en interiores.", 1350, 17, "Electrodomésticos", [2]string{"electric indoor grill nonstick tabletop kitchen appliance", "electric grill plate detail ridges nonstick cooking"}},
		{"Humidificador Ultrasónico", "Humidificador de niebla fría con tanque de 3L y apagado automático.", 890, 19, "Electrodomésticos", [2]string{"ultrasonic cool mist humidifier 3 liter home appliance white", "humidifier mist output detail modern minimalist design"}},
		{"Báscula Digital de Cocina", "Báscula digital de precisión con plataforma de acero inoxidable.", 320, 40, "Electrodomésticos", [2]string{"digital kitchen scale stainless steel precision cooking tool", "kitchen scale display detail stainless platform modern"}},
		{"Mini Refrigerador 4L", "Mini refrigerador portátil para bebidas, cosméticos o medicamentos.", 1150, 14, "Electrodomésticos", [2]string{"mini portable fridge 4 liter compact cooler white appliance", "mini fridge open door detail small portable refrigerator"}},
		{"Licuadora Personal Portátil", "Licuadora portátil recargable USB para smoothies individuales.", 590, 35, "Electrodomésticos", [2]string{"portable personal blender USB rechargeable smoothie bottle", "portable blender detail blade base travel bottle appliance"}},
		{"Molino de Café Eléctrico", "Molino de café con cuchillas de acero inoxidable y capacidad para 60g.", 480, 27, "Electrodomésticos", [2]string{"electric coffee grinder stainless steel blade kitchen appliance", "coffee grinder open lid beans detail compact appliance"}},
		{"Olla de Cocción Lenta 6L", "Olla de cocción lenta programable, ideal para guisos y caldos.", 1750, 13, "Electrodomésticos", [2]string{"slow cooker 6 liter programmable kitchen appliance crockpot", "slow cooker ceramic pot detail control panel kitchen"}},
		{"Deshidratador de Alimentos", "Deshidratador con 5 bandejas para frutas, jerky y snacks saludables.", 1980, 10, "Electrodomésticos", [2]string{"food dehydrator 5 trays kitchen appliance healthy snacks", "dehydrator trays detail stacked clear kitchen appliance"}},
		// Ofertas
		{"Set de 4 Tazas de Talavera", "Juego de 4 tazas de talavera pintadas a mano, precio especial por temporada.", 720, 15, "Ofertas", [2]string{"set of 4 mexican talavera mugs hand painted blue white", "talavera mug closeup hand painted ceramic mexican pottery"}},
		{"Licuadora Compacta en Oferta", "Licuadora compacta de 600W, ideal para espacios pequeños. Oferta limitada.", 899, 20, "Ofertas", [2]string{"compact blender 600W kitchen appliance sale offer product photo", "compact blender detail blade jar small kitchen appliance"}},
		{"Blusa Bordada con Descuento", "Blusa bordada a mano con descuento especial, diseño floral tradicional.", 550, 18, "Ofertas", [2]string{"mexican embroidered blouse sale colorful floral handmade", "embroidered blouse detail flowers discount fashion mexican"}},
		{"Cafetera Manual en Promoción", "Cafetera de prensa francesa de vidrio y acero, promoción especial.", 450, 22, "Ofertas", [2]string{"french press coffee maker glass stainless steel promotion", "french press detail plunger glass carafe kitchen"}},
		{"Canasta Artesanal Oferta", "Canasta tejida a mano en oferta, perfecta para regalo o decoración.", 250, 30, "Ofertas", [2]string{"handwoven mexican basket artisan gift offer natural fiber", "woven basket texture detail handmade craft sale"}},
		{"Tostador Compacto Oferta", "Tostador compacto de 2 rebanadas a precio especial de temporada.", 499, 25, "Ofertas", [2]string{"compact 2 slice toaster kitchen appliance special offer", "toaster detail compact design stainless steel sale"}},
		{"Rebozo Ligero en Oferta", "Rebozo ligero multicolor con descuento por fin de temporada.", 690, 14, "Ofertas", [2]string{"lightweight mexican rebozo colorful shawl sale offer", "rebozo fabric fringe detail colorful woven textile"}},
		{"Hervidor Eléctrico Promoción", "Hervidor eléctrico 1.5L en promoción, apagado automático.", 390, 28, "Ofertas", [2]string{"electric kettle 1.5L promotional offer kitchen appliance", "electric kettle detail handle base modern kitchen sale"}},
		{"Servilletas Bordadas Set x6", "Set de 6 servilletas de tela con bordado artesanal, oferta especial.", 420, 20, "Ofertas", [2]string{"set of 6 embroidered cloth napkins mexican artisan offer", "embroidered napkin corner detail handmade textile craft"}},
		{"Ventilador de Escritorio Oferta", "Ventilador compacto de escritorio con 2 velocidades, precio reducido.", 350, 24, "Ofertas", [2]string{"compact desk fan 2 speed home appliance sale offer", "desk fan detail blades compact modern design"}},
		{"Cojín Bordado Otomí Oferta", "Cojín decorativo con bordado otomí multicolor en oferta.", 380, 16, "Ofertas", [2]string{"otomi embroidered decorative pillow colorful mexican sale", "embroidered pillow detail otomi pattern handmade textile"}},
		{"Plancha de Vapor en Promoción", "Plancha de vapor ligera con suela antiadherente, precio de promoción.", 520, 21, "Ofertas", [2]string{"steam iron nonstick soleplate promotion home appliance", "steam iron detail steam holes handle modern appliance"}},
		{"Bolsa Tote Artesanal Oferta", "Bolsa tote de tela con bordado mexicano, oferta por tiempo limitado.", 340, 23, "Ofertas", [2]string{"mexican embroidered tote bag artisan fabric sale offer", "tote bag embroidery detail colorful handmade mexican"}},
		{"Parrilla Panini en Oferta", "Parrilla panini compacta con placas antiadherentes, oferta especial.", 780, 15, "Ofertas", [2]string{"panini press grill compact nonstick kitchen appliance offer", "panini grill closed detail plates kitchen sale"}},
		{"Mantel Bordado Artesanal", "Mantel rectangular con bordado floral hecho a mano, precio especial.", 860, 12, "Ofertas", [2]string{"mexican embroidered tablecloth floral handmade artisan offer", "embroidered tablecloth corner detail flowers textile craft"}},
		{"Batidora de Mano en Oferta", "Batidora de mano 300W con accesorios, oferta de temporada.", 430, 27, "Ofertas", [2]string{"hand mixer 300W kitchen appliance accessories sale offer", "hand mixer detail beaters stainless steel kitchen tool"}},
		{"Portavasos de Talavera x4", "Set de 4 portavasos de talavera con diseños variados, oferta.", 290, 30, "Ofertas", [2]string{"set of 4 talavera coasters mexican ceramic colorful offer", "talavera coaster detail hand painted pattern pottery"}},
		{"Lámpara Artesanal de Papel", "Lámpara decorativa de papel amate con diseño tradicional, oferta.", 560, 14, "Ofertas", [2]string{"mexican amate paper lamp traditional handmade decorative offer", "amate paper lamp glow detail artisan mexican craft"}},
		{"Cafetera de Cápsulas Oferta", "Cafetera de cápsulas compacta con depósito de 600ml, en oferta.", 1290, 11, "Ofertas", [2]string{"capsule coffee machine compact 600ml kitchen appliance offer", "capsule coffee maker detail cup tray modern design"}},
		{"Tapete Pequeño de Telar", "Tapete pequeño tejido en telar con colores vivos, oferta especial.", 480, 18, "Ofertas", [2]string{"small handwoven mexican rug colorful loom textile offer", "woven rug pattern detail bright colors artisan craft"}},
		{"Juego de Jarra y Vasos Vidrio", "Juego de jarra con 6 vasos de vidrio soplado, promoción especial.", 650, 16, "Ofertas", [2]string{"glass pitcher and 6 glasses set blown glass drinkware offer", "blown glass pitcher detail clear elegant drinkware set"}},
		{"Morral Bordado Huasteco", "Morral de tela con bordado huasteco colorido, precio de oferta.", 390, 22, "Ofertas", [2]string{"huastec embroidered crossbody bag colorful mexican artisan offer", "embroidered morral bag detail huastec flowers handmade"}},
		{"Sandwichera Grill Oferta", "Sandwichera grill 2 en 1 con placas removibles, oferta limitada.", 840, 13, "Ofertas", [2]string{"2 in 1 sandwich grill removable plates kitchen appliance sale", "sandwich grill open plates detail nonstick appliance"}},
		{"Espejo con Marco de Talavera", "Espejo decorativo con marco de talavera pintada a mano, oferta.", 980, 9, "Ofertas", [2]string{"decorative mirror talavera tile frame hand painted mexican", "talavera mirror frame detail colorful ceramic tiles craft"}},
		{"Vaso Térmico Artesanal", "Vaso térmico con funda tejida artesanalmente, promoción.", 320, 28, "Ofertas", [2]string{"thermal tumbler with handmade woven sleeve mexican artisan offer", "tumbler woven sleeve detail colorful textile craft"}},
		// More Artesanías / mix to reach 100
		{"Copalera de Barro Negro", "Copalera artesanal de barro negro de Oaxaca para incienso tradicional.", 280, 30, "Artesanías", [2]string{"mexican black clay copal incense burner oaxaca artisan", "barro negro copalera detail traditional mexican pottery"}},
		{"Maracas Pintadas a Mano", "Par de maracas de madera pintadas a mano con motivos folklóricos.", 220, 40, "Artesanías", [2]string{"mexican hand painted wooden maracas folk art colorful pair", "maracas painted detail traditional mexican music instrument"}},
		{"Nacimiento de Barro Miniatura", "Nacimiento navideño en miniatura de barro modelado y pintado a mano.", 480, 18, "Artesanías", [2]string{"mexican miniature nativity scene clay hand painted folk art", "clay nativity figures detail handmade mexican christmas craft"}},
		{"Portarretratos de Talavera", "Portarretratos decorado con azulejos de talavera pintados a mano.", 560, 15, "Artesanías", [2]string{"talavera picture frame hand painted mexican ceramic decorative", "talavera frame tile detail colorful mexican pottery"}},
		{"Muñeca de Trapo Artesanal", "Muñeca de trapo tradicional mexicana hecha a mano con vestidos coloridos.", 350, 25, "Artesanías", [2]string{"traditional mexican rag doll handmade colorful dress folk art", "mexican rag doll detail embroidered dress handmade craft"}},
	}
}
