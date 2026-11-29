# dbonthego : rapport

`dbonthego` est un SGBD simplifié écrit en Go : un sous-ensemble de SQL (`CREATE TABLE`, `CREATE INDEX`, `INSERT`, `SELECT`, `UPDATE`, `DELETE`) au-dessus d'un magasin clé-valeur ordonné, persisté par un journal append-only. Ce rapport décrit l'architecture, justifie les structures de données, donne la complexité théorique des opérations, puis confronte cette théorie aux benchmarks (`bench/results.txt`).

## 1. Architecture

```
  REPL (cmd/dbonthego/main.go, .compact)  API Go (dbonthego.go, internal/engine/api.go)
  db.Exec("SQL ...")                      CreateTable, InsertRow, SelectValues,
          |                               CreateIndex, UpdateRow, DeleteRow
          v                                       |
  +---------------------------------+             |
  | Parser (internal/sql/parser.go) | --- AST --+ |
  +---------------------------------+           v v
                         +--------------------------------------+
                         | Exécuteur / planificateur            |
                         | (internal/engine : table.go,         |
                         | index.go, row.go)                    |
                         | pk complète -> Get ; plage de pk ->  |
                         | Scan ; condition indexée -> index ;  |
                         | sinon scan complet                   |
                         +------------------+-------------------+
                                            | []Op (Set/Del)
                                            v
                         +--------------------------------------+
                         | KV (storage/kv.go) : Apply, Get,     |
                         | Scan, Compact                        |
                         +---------+----------------+-----------+
                                   |                |
              Log (storage/log.go) |                |   Store en mémoire (storage/store.go)
        enregistrement = en-tête + |                |   - BTreeStore (défaut)
        CRC32 + ops ; 1 write +    |                |   - HashStore
        1 fsync par instruction    v                v   - SortedSliceStore
                         fichier .db (append-only)   (reconstruit à l'ouverture par rejeu)
```

**Espaces de clés** (tout est dans le même `Store`, séparé par préfixe) :

| Préfixe                          | Contenu                    | Clé                                                         |
| -------------------------------- | -------------------------- | ----------------------------------------------------------- |
| `@schema_<table>`                | schéma JSON de la table    | littérale                                                   |
| `0x01 <table> 0x00`              | lignes                     | préfixe + clé primaire encodée ; valeur = colonnes hors clé |
| `0x02 <table> 0x00 <index> 0x00` | entrées d'index secondaire | préfixe + valeur indexée + clé primaire                     |

**Encodage de clé** (`Cell.EncodeKey`) : il préserve l'ordre, de sorte que l'ordre lexicographique des octets est l'ordre des valeurs.

## 2. Choix de structures de données

**Trois `Store` interchangeables** (interface dans `internal/storage/store.go`), pour pouvoir les comparer :

- **`BTreeStore` (défaut)** : B+tree en mémoire, ordre `btreeMaxKeys = 32` (16 minimum hors racine), valeurs uniquement dans les feuilles, feuilles chaînées. `Get`/`Set`/`Del` en O(log n), `Scan` en O(log n + k) en parcourant la chaîne de feuilles. Aucun cas pathologique.
- **`HashStore`** : `map` Go. Point d'accès en O(1) moyen, mais aucun ordre : `Scan` doit parcourir les n clés, garder celles de la plage et les trier.
- **`SortedSliceStore`** : tableau trié, recherche dichotomique. Très bon en lecture et en scan, mais chaque insertion/suppression décale O(n) éléments.

Le B+tree est choisi par défaut parce qu'un SGBD a besoin à la fois d'accès ponctuels et de scans de plages (clé primaire, index), et parce que c'est la seule des trois structures sans opération en O(n) ou O(n log n) dans le cas courant.

**Journal append-only + CRC** : l'écriture séquentielle est la forme d'E/S la moins chère et garantit qu'une écriture partielle ne corrompt pas les données déjà écrites. Chaque enregistrement porte un CRC32 : au rejeu (`Log.Replay`), le premier enregistrement tronqué ou au CRC invalide marque la fin des données valides et le fichier est tronqué à cet endroit. Le coût est que le journal grossit avec les réécritures et suppressions, d'où `KV.Compact`, qui réécrit uniquement l'état vivant (par blocs d'au plus `compactChunkOps = 10 000` ops) dans un fichier temporaire, `fsync`, `rename`, `fsync` du répertoire.

**Données en mémoire** : le `Store` contient tout ; le journal ne sert qu'à la durabilité et au rejeu à l'ouverture.

## 3. Complexité

n = lignes de la table, k = lignes retournées, i = index de la table, L = enregistrements du journal.

| Opération                            | B+tree (défaut)          | Hash map   | Sorted slice |
| ------------------------------------ | ------------------------ | ---------- | ------------ |
| Store Get                            | O(log n)                 | O(1) moy.  | O(log n)     |
| Store Set / Del                      | O(log n)                 | O(1) moy.  | O(n)         |
| Store Scan (k résultats)             | O(log n + k)             | O(n log n) | O(log n + k) |
| SELECT par pk complète               | O(log n)                 | O(1)       | O(log n)     |
| SELECT via index (k correspondances) | O(log n + k·log n)       | —          | —            |
| SELECT plage de pk                   | O(log n + k)             | O(n log n) | O(log n + k) |
| SELECT scan complet                  | O(n)                     | O(n log n) | O(n)         |
| INSERT / DELETE                      | O((1+i)·log n) + 1 fsync |            |              |
| UPDATE                               | O((1+i)·log n) + 1 fsync |            |              |
| CREATE INDEX                         | O(n·log n)               |            |              |
| Ouverture (rejeu)                    | O(L·log n)               |            |              |
| Compact                              | O(n) + O(n) d'écriture   |            |              |

## 4. Benchmarks

### 4.0 Méthodologie

- **Reproduction** : `bench/run.sh` (arguments `go test` supplémentaires acceptés, ex. `-short`). Il lance `go test -bench . -benchmem -count=1`, écrit `bench/results.txt`, puis régénère les graphiques (`bench/plot.py`).
- **Machine** (en-tête de `results.txt`).
- **Système de fichiers** : les fichiers de base sont créés par `bench/run.sh` sur un répertoire disque (`$HOME/.cache`, ici **btrfs**), et non dans `/tmp` qui est un tmpfs sur cette machine, où `fsync` serait quasi gratuit. Les `fsync` mesurés sont donc réalistes.
- **Reproductibilité** : générateur pseudo-aléatoire à graine fixe (PCG) ; tailles N ∈ {10³, 10⁴, 10⁵, 10⁶}.
- **Durée de benchtime** : `benchtime` Go par défaut (1 s). Plusieurs benchmarks à grande taille ne tournent donc qu'**une seule itération** (colonne « it. » dans les tableaux) : ce sont alors des mesures uniques, sensibles au bruit (GC, cache, système).
- **Métriques** : `ns/elem` = temps par élément pour les benchmarks dont une itération traite N éléments (`Insert*`, `Delete`, `GroupCommit`, `IndexMaintenance`) ; `ns/op` = temps par opération pour les benchmarks par opération (`Get`, `ScanRange`, `SecondaryIndex`, `RangeQuery`, ouverture dans `Compaction`). Les graphiques sont en échelles log-log.

Convention des tableaux : valeurs brutes de `results.txt` (converties en µs/ms/s quand utile). « it. » = nombre d'itérations rapporté par `go test`.

### 4.1 Magasin

Ces benchmarks mesurent directement les trois structures en mémoire, sans journal ni `fsync`, afin d'isoler le coût de la structure elle-même.

**Pourquoi le slice s'arrête à 10⁵.** Pour insérer ou supprimer, le tableau trié doit décaler en moyenne la moitié de ses éléments à chaque opération, soit un coût total en O(n²). À 10⁶ éléments, cela représenterait de l'ordre de 24 To de mémoire déplacée (estimation, pas une mesure : environ n²/2 décalages de 48 octets, la taille d'une entrée `sliceEntry`), et le benchmark ne se terminerait pas en un temps raisonnable. Nous avons donc arrêté à 10⁵ les benchmarks d'écriture du slice ; par simplicité, la même limite s'applique à l'insertion séquentielle, même si celle-ci ne décale rien.

#### Insertion aléatoire (ns/elem)

![Insertion aléatoire](bench/store_InsertRandom.png)

| N   | hash          | slice          | btree         |
| --- | ------------- | -------------- | ------------- |
| 10³ | 278,2         | 409,1          | 261,2         |
| 10⁴ | 298,2         | 2 636          | 456,2         |
| 10⁵ | 149,2         | 83 257 (1 it.) | 570,1         |
| 10⁶ | 484,9 (3 it.) | —              | 1 288 (1 it.) |

Le tableau trié est de loin le plus lent, et l'écart se creuse à mesure que la table grossit : à 10⁵ éléments, il est déjà environ 150 fois plus lent que le B+tree. C'est cohérent avec sa complexité en O(n) par insertion. Comme le tableau doit rester trié, chaque nouvelle valeur doit être placée au bon endroit. Trouver cette place est rapide (recherche dichotomique), mais il faut ensuite décaler d'une case tous les éléments qui suivent pour lui faire de la place, et plus le tableau est grand, plus il y a d'éléments à déplacer.

Dès que la table grossit, le hash est le plus rapide : il calcule l'emplacement de la clé directement à partir de son empreinte, sans comparer de clés ni maintenir d'ordre. Le B+tree reste raisonnable, en O(log n), mais il paie la descente dans l'arbre : à chaque niveau, il cherche dans un nœud puis suit un pointeur vers une autre zone de la mémoire, et il doit de temps en temps scinder un nœud plein. Le léger creux du hash à 10⁵ relève du bruit de mesure (ramasse-miettes, agrandissement de la `map`), pas d'un comportement de la structure.

#### Insertion séquentielle (ns/elem)

![Insertion séquentielle](bench/store_InsertSequential.png)

| N   | hash          | slice | btree         |
| --- | ------------- | ----- | ------------- |
| 10³ | 171,1         | 188,0 | 169,7         |
| 10⁴ | 214,2         | 283,6 | 187,1         |
| 10⁵ | 228,5         | 325,1 | 350,4         |
| 10⁶ | 439,4 (3 it.) | —     | 296,5 (4 it.) |

Quand les clés arrivent dans l'ordre croissant, les trois structures se valent. Le tableau trié n'a plus rien à décaler : chaque nouvelle clé est la plus grande, elle s'ajoute simplement à la fin. Le B+tree insère toujours dans la feuille la plus à droite, qui reste dans le cache du processeur : à 10⁶, il est même plus rapide que le hash, et environ quatre fois plus rapide qu'en insertion aléatoire. Le hash, lui, ne tire aucun avantage de l'ordre des clés, puisqu'il les disperse de toute façon. Ce test montre que le coût du B+tree en insertion aléatoire vient surtout des accès mémoire dispersés, plus que du nombre de comparaisons.

#### Lecture ponctuelle `Get` (ns/op)

![Get](bench/store_Get.png)

| N   | hash  | slice | btree |
| --- | ----- | ----- | ----- |
| 10³ | 16,47 | 177,3 | 143,6 |
| 10⁴ | 19,84 | 276,7 | 223,9 |
| 10⁵ | 41,62 | 583,4 | 646,3 |
| 10⁶ | 115,1 | 1 241 | 1 677 |

Le hash est le plus rapide pour retrouver une clé : il va directement au bon emplacement, alors que le tableau trié et le B+tree doivent faire une recherche dichotomique en O(log n). Entre ces deux-là, le tableau trié prend l'avantage sur les grandes tailles : il fait une seule recherche dans un tableau contigu, alors que le B+tree enchaîne 4 à 5 nœuds situés à des endroits différents de la mémoire. À petite taille, c'est encore le B+tree qui est le plus rapide des deux.

On remarque aussi que les temps augmentent plus vite que ne le prévoit la théorie, y compris pour le hash, censé être en O(1). Quand la structure ne tient plus dans les caches du processeur, chaque accès à la mémoire coûte plus cher : à ces tailles, c'est la mémoire, plus que le nombre d'opérations, qui fixe le coût.

#### Scan de 100 clés `ScanRange` (ns/op)

![ScanRange](bench/store_ScanRange.png)

| N   | hash       | slice | btree |
| --- | ---------- | ----- | ----- |
| 10³ | 38 281     | 1 143 | 1 222 |
| 10⁴ | 314 762    | 1 263 | 813,2 |
| 10⁵ | 3 540 698  | 1 408 | 1 606 |
| 10⁶ | 64 653 650 | 2 578 | 7 572 |

C'est ici que le hash montre sa faiblesse. Il ne range pas les clés dans l'ordre : pour trouver 100 clés consécutives, il doit parcourir toute la table, garder celles qui tombent dans l'intervalle, puis les trier. Son temps augmente donc avec la taille de la table alors qu'on ne demande que 100 résultats, et à 10⁶ il est plusieurs milliers de fois plus lent que le B+tree.

Le tableau trié et le B+tree trouvent le début de l'intervalle par recherche dichotomique, puis lisent les 100 clés suivantes à la suite : leur coût dépend surtout du nombre de résultats, pas de la taille de la table. À grande taille, le tableau trié est le plus rapide (environ trois fois plus que le B+tree à 10⁶), car ses clés sont contiguës alors que le B+tree doit passer d'une feuille à la suivante.

#### Suppression aléatoire (ns/elem)

![Delete](bench/store_Delete.png)

| N   | hash          | slice          | btree         |
| --- | ------------- | -------------- | ------------- |
| 10³ | 62,90         | 819,1          | 195,9         |
| 10⁴ | 58,48         | 7 053          | 243,6         |
| 10⁵ | 69,61         | 67 920 (1 it.) | 426,3         |
| 10⁶ | 150,0 (7 it.) | —              | 1 046 (1 it.) |

Les suppressions se comportent comme les insertions. Le tableau trié doit refermer le trou laissé par l'élément supprimé en décalant d'une case vers la gauche tous les éléments qui suivent : il est à nouveau le plus lent, en O(n) par suppression. Le hash retire directement la clé de son emplacement et reste le plus rapide. Le B+tree reste en O(log n), avec de temps en temps un rééquilibrage (emprunt à un nœud voisin ou fusion de deux nœuds).

#### Bilan

On s'attendait à ce que le hash gagne les lectures ponctuelles et perde lourdement sur les scans, que le tableau trié soit bon en lecture mais lent en écriture, et que le B+tree soit bon partout. Les mesures le confirment dans l'ensemble, avec deux surprises.

1. **Le hash est aussi plus rapide que le B+tree pour les insertions et suppressions aléatoires.** À chaque niveau de l'arbre, le B+tree compare des clés stockées dans des zones de mémoire séparées, et ces accès dispersés coûtent cher ; s'y ajoutent les scissions et les fusions de nœuds.
2. **À très grande taille, le tableau trié lit plus vite que le B+tree**, en lecture ponctuelle comme en scan. Les deux sont en O(log n) : la différence vient de ce qu'un tableau contigu se lit mieux qu'une suite de nœuds éparpillés en mémoire.

Le B+tree n'est donc pas le plus rapide partout, mais c'est la seule des trois structures sans cas catastrophique : pas d'écriture en O(n) comme le tableau trié, pas de scan qui parcourt toute la table comme le hash. Un SGBD a besoin à la fois de lectures ponctuelles, d'écritures et de requêtes par intervalle, et c'est ce qui fait du B+tree le meilleur choix par défaut.

### 4.2 Niveau SQL

#### Index secondaire vs scan complet (ns/op)

Requête `select ... where a = v` renvoyant environ 10 lignes (`SecondaryIndex`).

![Index secondaire](bench/secondary_index.png)

| N   | scan complet        | via index | rapport  |
| --- | ------------------- | --------- | -------- |
| 10³ | 191 299 (6 205 it.) | 10 962    | ≈ ×17,5  |
| 10⁴ | 2 090 610           | 12 611    | ≈ ×166   |
| 10⁵ | 22 621 208          | 18 861    | ≈ ×1 199 |
| 10⁶ | 194 975 205 (6 it.) | 29 337    | ≈ ×6 646 |

Sans index, la base n'a pas d'autre choix que de lire toutes les lignes de la table et de tester la condition sur chacune : le temps augmente proportionnellement à la taille de la table. Avec l'index, elle va directement aux lignes concernées : une recherche dans l'index donne les clés primaires des lignes qui correspondent, puis chacune est lue par sa clé. Le temps reste presque constant quelle que soit la taille de la table, si bien qu'à un million de lignes la requête indexée est plusieurs milliers de fois plus rapide.

#### Requête de plage sur clé primaire : hash vs B+tree (ns/op)

Requête `select ... where id >= x and id < x+100` (`RangeQuery`). Le chemin SQL complet est mesuré (analyse, exécution, décodage de 100 lignes).

![Plage de pk](bench/range_query.png)

| N   | hash                | btree  |
| --- | ------------------- | ------ |
| 10³ | 88 570              | 47 516 |
| 10⁴ | 261 471             | 51 649 |
| 10⁵ | 3 086 208           | 60 861 |
| 10⁶ | 59 161 452 (19 it.) | 54 525 |

Avec le B+tree, la requête trouve la première clé de l'intervalle puis lit les lignes suivantes dans l'ordre. Son temps reste quasiment le même de 10³ à 10⁶ lignes, car il dépend surtout des 100 lignes renvoyées. Avec le hash, les clés ne sont pas ordonnées : la base doit parcourir toute la table pour trouver celles de l'intervalle, et le temps grandit avec la table, jusqu'à un écart de plus de mille fois à un million de lignes. C'est la raison principale pour laquelle un SGBD s'appuie sur une structure ordonnée.

#### Group commit (ns/elem)

Insérer N lignes dans une base vide : N instructions à une ligne (N `fsync`) contre une instruction à N lignes (1 `fsync`).

![Group commit](bench/group_commit.png)

| N   | N instructions (`single`) | 1 instruction (`batch`) | gain     |
| --- | ------------------------- | ----------------------- | -------- |
| 10³ | 4 375 616 (1 it.)         | 6 304                   | ≈ ×694   |
| 10⁴ | 4 439 647 (1 it.)         | 1 792                   | ≈ ×2 478 |

Un `fsync` force le système à écrire physiquement les données sur le disque, ce qui prend plusieurs millisecondes sur cette machine (environ 4,4 ms). Avec une instruction par ligne, on paie ce prix à chaque ligne, et c'est lui qui fixe presque entièrement le coût d'une insertion. En regroupant toutes les lignes dans une seule instruction, on ne paie qu'un `fsync` pour tout le lot : le coût par ligne tombe à quelques microsecondes, et il baisse encore quand le lot grandit, puisque ce `fsync` unique est réparti sur davantage de lignes. En contrepartie, les lignes d'un lot ne sont durables qu'une fois le lot entier écrit.

#### Compaction (ns/op et octets)

On remplit le journal avec N insertions, puis N réécritures et N/2 suppressions, et on mesure le temps d'ouverture de la base avec ou sans compaction préalable. Les réécritures et suppressions sont appliquées par grands lots pour que la préparation reste rapide ; cela ne change pas le nombre d'opérations que l'ouverture doit rejouer.

![Compaction](bench/compaction.png)

| N   | Open avant (ns/op)  | Open après (ns/op)  | gain   | fichier avant (octets) | fichier après (octets) | réduction |
| --- | ------------------- | ------------------- | ------ | ---------------------- | ---------------------- | --------- |
| 10³ | 791 772             | 339 651             | ≈ ×2,3 | 120 005                | 27 634                 | ≈ ×4,3    |
| 10⁴ | 6 661 167           | 1 776 918           | ≈ ×3,7 | 1 218 005              | 279 634                | ≈ ×4,4    |
| 10⁵ | 70 662 394          | 15 491 542          | ≈ ×4,6 | 12 378 269             | 2 844 694              | ≈ ×4,4    |
| 10⁶ | 772 389 353 (2 it.) | 162 767 347 (7 it.) | ≈ ×4,7 | 125 780 969            | 28 945 234             | ≈ ×4,3    |

Sans compaction, le journal garde tout l'historique : chaque réécriture ou suppression ajoute un enregistrement, et les anciennes versions restent dans le fichier. À l'ouverture, il faut rejouer tout cet historique pour reconstruire l'état en mémoire. La compaction réécrit le fichier avec seulement l'état actuel, ce qui le rend ici environ quatre fois plus petit. L'ouverture devient plus rapide d'autant, puisqu'il y a moins d'opérations à rejouer. Le gain est plus faible sur les petites bases, où les coûts fixes (ouvrir le fichier, le synchroniser) pèsent davantage.

#### Coût de maintenance des index (ns/elem)

Chargement de N lignes dans une base neuve avec 0 à 3 index secondaires, par `INSERT` multi-lignes de **1000 lignes** (donc N/1000 `fsync`).

![Maintenance des index](bench/index_maintenance.png)

| N   | idx=0         | idx=1         | idx=2          | idx=3          |
| --- | ------------- | ------------- | -------------- | -------------- |
| 10³ | 6 765         | 6 893         | 8 078          | 9 151          |
| 10⁴ | 6 015         | 7 018         | 8 859          | 8 161          |
| 10⁵ | 6 565 (2 it.) | 8 568 (2 it.) | 7 810 (2 it.)  | 10 722 (1 it.) |
| 10⁶ | 6 054 (1 it.) | 8 124 (1 it.) | 11 167 (1 it.) | 12 758 (1 it.) |

Chaque index ajoute une entrée à écrire pour chaque ligne insérée : plus il y a d'index, plus l'insertion coûte cher, ce qui correspond au O((1+i)·log n) attendu. À un million de lignes, passer de zéro à trois index double à peu près le temps d'insertion.

Le surcoût reste modéré parce que le `fsync` occupe déjà la plus grande partie du temps : avec des lots de 1000 lignes, il représente environ 65 à 75 % du coût d'une insertion sans index (estimation tirée du coût d'un `fsync` mesuré dans le benchmark de group commit). Le travail lié aux index s'ajoute donc à un coût déjà dominé par le disque. Quelques points sortent de la tendance, par exemple deux index plus rapides qu'un seul à 10⁵ : ils reposent sur une ou deux itérations seulement et relèvent du bruit de mesure.

## 5. Synthèse des optimisations

Le tableau ci-dessous reprend chaque optimisation, la compare à la version naïve qu'elle remplace et donne le gain mesuré à la plus grande taille testée. Les détails de chaque mesure sont au §4 ; à grande taille, ce sont souvent des mesures uniques, à lire comme des ordres de grandeur (§4.0).

| Optimisation                                      | Implémentation naïve                                        | Complexité naïve → optimisée                                               | Gain mesuré (N, ratio avec opérandes)                                                                                                                              | Coût / contrepartie                                                                                                             |
| ------------------------------------------------- | ----------------------------------------------------------- | -------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------- |
| B+tree comme structure en mémoire (plages)        | `HashStore` : `Scan` parcourt les n clés                    | O(n log n) → O(log n + k)                                                  | `ScanRange`, N = 10⁶ : ≈ ×8 500 (64 653 650 / 7 572 ns/op)                                                                                                         | `Get` plus lent que le hash : ≈ ×15 à 10⁶ (1 677 / 115,1 ns/op) ; insertion aléatoire ≈ ×2,7 plus lente (1 288 / 484,9 ns/elem) |
| B+tree comme structure en mémoire (écritures)     | `SortedSliceStore` : décalage de O(n) éléments par écriture | O(n) → O(log n) par insertion                                              | `InsertRandom`, N = 10⁵ : ≈ ×146 (83 257 / 570,1 ns/elem) ; `Delete`, N = 10⁵ : ≈ ×159 (67 920 / 426,3 ns/elem)                                                    | Slice plus rapide en lecture à 10⁶ : `Get` ≈ ×1,35 (1 677 / 1 241 ns/op), `ScanRange` ≈ ×2,9 (7 572 / 2 578 ns/op)              |
| Index secondaire                                  | Scan complet de la table                                    | O(n) → O(log n + k·log n)                                                  | `SecondaryIndex`, N = 10⁶ : ≈ ×6 646 (194 975 205 / 29 337 ns/op)                                                                                                  | Entrées d'index à maintenir à chaque écriture et espace supplémentaire (voir dernière ligne)                                    |
| Requête de plage sur clé primaire (B+tree)        | Hash map : parcours des n clés puis tri                     | O(n log n) → O(log n + k)                                                  | `RangeQuery`, N = 10⁶ : ≈ ×1 085 (59 161 452 / 54 525 ns/op)                                                                                                       | Aucune pour la plage ; renoncer au hash revient à perdre le `Get` en O(1)                                                       |
| Group commit / `INSERT` multi-lignes              | 1 `fsync` par ligne (N instructions à une ligne)            | N `fsync` → 1 `fsync`                                                      | `GroupCommit`, N = 10⁴ : ≈ ×2 478 (4 439 647 / 1 792 ns/elem)                                                                                                      | Atomicité et durabilité à la granularité de l'instruction : en cas de panne, tout le lot est perdu ou conservé                  |
| Compaction du journal                             | Journal non compacté : rejeu de toutes les opérations       | Rejeu O(L·log n) → O(n·log n) (L : opérations du journal, n : état vivant) | `Compaction`, N = 10⁶ : ouverture ≈ ×4,7 (772 389 353 / 162 767 347 ns/op) ; fichier ≈ ×4,3 plus petit (125 780 969 / 28 945 234 octets)                           | Réécriture complète du fichier, en O(n)                                                                                         |
| Maintenance des index sur `INSERT` (contrepartie) | 0 index                                                     | O(log n) → O((1+i)·log n) par ligne                                        | `IndexMaintenance`, N = 10⁶ : 3 index ≈ ×2,1 plus lent que 0 index (12 758 / 6 054 ns/elem) ; 1 index : ≈ ×1,3 (8 124 / 6 054) ; 2 index : ≈ ×1,8 (11 167 / 6 054) | Surcoût borné car le `fsync` par lot de 1000 lignes domine (§4.2)                                                               |

Points principaux :

- **Le choix de la structure en mémoire est un compromis.** Le hash est imbattable pour retrouver une clé précise, puisqu'il va directement au bon emplacement, mais il ne connaît pas l'ordre des clés : dès qu'une requête porte sur un intervalle, il doit parcourir toute la table. Le tableau trié fait l'inverse : il lit très bien, mais chaque écriture l'oblige à décaler une partie du tableau. Le B+tree est rarement le plus rapide, mais il n'est jamais catastrophique, et c'est pour cela que nous l'avons retenu par défaut.
- **L'index secondaire est l'optimisation la plus spectaculaire en lecture.** Au lieu de lire toute la table pour trouver quelques lignes, la base va directement les chercher, et à un million de lignes la requête devient plusieurs milliers de fois plus rapide. Le prix se paie à l'écriture : chaque index ajoute une entrée à maintenir pour chaque ligne insérée, modifiée ou supprimée, et trois index doublent à peu près le temps d'insertion.
- **Le group commit montre que le disque coûte plus cher que tout le reste.** Un `fsync` prend plusieurs millisecondes, alors que le travail en mémoire pour une ligne se compte en microsecondes. Regrouper les lignes dans une seule instruction permet de ne payer ce `fsync` qu'une fois pour tout le lot, ce qui rend l'insertion des milliers de fois plus rapide. En contrepartie, une ligne n'est durable qu'une fois son lot entièrement écrit.
- **La compaction évite que le journal grossisse indéfiniment.** Comme le journal garde chaque réécriture et chaque suppression, il finit par contenir beaucoup plus d'opérations que l'état réel de la base. En le réécrivant avec seulement l'état actuel, le fichier devient environ quatre fois plus petit et l'ouverture d'autant plus rapide, au prix d'une réécriture complète du fichier.

## 6. Conclusion

Nous avons choisi le B+tree comme structure en mémoire par défaut, parce qu'un SGBD a besoin à la fois d'accès ponctuels et de scans de plages, et que c'est la seule des trois structures comparées sans opération en O(n) ni en O(n log n) dans le cas courant. Les mesures confirment l'essentiel de la théorie : le slice trié explose sur les écritures aléatoires (O(n) par insertion), le hash est inutilisable pour les plages et l'index secondaire rend la lecture presque indépendante de la taille de la table. Elles nuancent aussi la théorie : le hash gagne aussi les écritures aléatoires, et le slice bat le B+tree sur `Get` et `ScanRange` à 10⁶, à cause des constantes et des défauts de cache plutôt que de la complexité asymptotique. Au niveau SQL, le `fsync` domine le coût des écritures : le group commit et l'`INSERT` multi-lignes sont l'optimisation la plus rentable, et ils masquent en partie le surcoût de maintenance des index. La compaction du journal réduit la taille du fichier et le temps d'ouverture. Enfin, les mesures à grande taille reposent souvent sur une seule itération et doivent être lues comme des ordres de grandeur.
