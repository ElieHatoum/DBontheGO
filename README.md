# dbonthego

`dbonthego` est un SGBD relationnel simplifié écrit en Go. Il gère des tables typées, un sous-ensemble de SQL, des index secondaires et un journal append-only sur disque. Les données vivent en mémoire dans une structure ordonnée (B+tree par défaut) reconstruite à l'ouverture en rejouant le journal.

L'analyse détaillée (architecture, complexités, benchmarks) se trouve dans [`REPORT.md`](REPORT.md).

## Fonctionnalités

- Types de colonnes `int64` et `string`, clé primaire (éventuellement composite).
- `CREATE TABLE`, `CREATE INDEX` (index secondaire sur une colonne).
- `INSERT` de plusieurs lignes en une instruction.
- `SELECT` avec projection de colonnes ou `*`, et `WHERE` avec `=`, `<`, `<=`, `>`, `>=` combinés par `AND`.
- `UPDATE` et `DELETE` ciblant une ligne par sa clé primaire complète.
- `EXPLAIN SELECT` : affiche le chemin d'accès choisi (`point`, `pk-range`, `index:<nom>`, `full-scan`).
- Persistance dans un fichier journal (une instruction = un enregistrement avec CRC32 et un `fsync`) ; récupération après crash par rejeu, en ignorant l'enregistrement final incomplet.
- Compaction du journal (`.compact`).
- Choix de la structure en mémoire : B+tree, table de hachage ou tableau trié.

## Prérequis

- Go 1.27.3 (voir `go.mod`).
- Python 3 et `matplotlib`, uniquement pour régénérer les graphiques des benchmarks.

## Compilation et lancement

```sh
go build -o dbonthego ./cmd/dbonthego
./dbonthego fichier.db
```

Le fichier est créé s'il n'existe pas. Le REPL lit une instruction par ligne sur l'entrée standard (prompt `> `) ; chaque instruction se termine par `;`. Une ligne qui commence par `.` est une commande du shell :

| Commande   | Effet                              |
| ---------- | ---------------------------------- |
| `.compact` | compacte le journal (affiche `ok`) |

Le REPL accepte aussi un script redirigé : `./dbonthego fichier.db < script.sql`.

## Syntaxe SQL

Les mots-clés sont insensibles à la casse. Toute instruction se termine par `;`.

```
CREATE TABLE t (col int64|string, ..., PRIMARY KEY (col, ...));
CREATE INDEX nom ON t (col);
INSERT INTO t VALUES (v, ...), (v, ...);
SELECT * | col, ... FROM t [WHERE col op v [AND col op v ...]];
UPDATE t SET col = v [, col = v ...] WHERE pkcol = v [AND pkcol = v ...];
DELETE FROM t WHERE pkcol = v [AND pkcol = v ...];
EXPLAIN SELECT ...;
```

Les valeurs sont des entiers ou des chaînes entre apostrophes (`'alice'`). Exemple de session réelle :

```
> CREATE TABLE users (id int64, name string, age int64, primary key (id));
0 row(s) affected
> INSERT INTO users VALUES (1, 'alice', 30), (2, 'bob', 25), (3, 'carol', 30);
3 row(s) affected
> SELECT * FROM users;
id	name	age
1	alice	30
2	bob	25
3	carol	30
> SELECT name, age FROM users WHERE age >= 30 AND id < 3;
name	age
alice	30
> EXPLAIN SELECT * FROM users WHERE age = 30;
plan
full-scan
> CREATE INDEX idx_age ON users (age);
0 row(s) affected
> EXPLAIN SELECT * FROM users WHERE age = 30;
plan
index:idx_age
> EXPLAIN SELECT * FROM users WHERE id = 2;
plan
point
> SELECT * FROM users WHERE age = 30;
id	name	age
1	alice	30
3	carol	30
> UPDATE users SET age = 26 WHERE id = 2;
1 row(s) affected
> DELETE FROM users WHERE id = 3;
1 row(s) affected
> SELECT * FROM users;
id	name	age
1	alice	30
2	bob	26
> .compact
ok
```

Le planificateur est à règles : égalité sur toute la clé primaire (`point`), sinon égalité puis intervalle sur une colonne indexée (`index:<nom>`), sinon condition sur la première colonne de clé (`pk-range`), sinon `full-scan`.

## API Go

Le paquet racine `dbonthego` expose l'API :

| Fonction                                                                       | Rôle                                                     |
| ------------------------------------------------------------------------------ | -------------------------------------------------------- |
| `Open(fichier)`                                                                | ouvre ou crée une base (store B+tree)                    |
| `OpenWithStore(fichier, NewBTreeStore \| NewHashStore \| NewSortedSliceStore)` | idem, avec la structure en mémoire choisie               |
| `db.CreateTable(nom, colonnes, clé)`                                           | crée une table                                           |
| `db.InsertRow(table, valeurs)`                                                 | insère une ligne ; renvoie `false` si la clé existe déjà |
| `db.SelectValues(table, colonnes, conds)`                                      | lecture avec conditions (`Cond{Column, Op, Value}`)      |
| `db.CreateIndex(nom, table, colonne)`                                          | crée un index secondaire                                 |
| `db.UpdateRow(table, clé, []NamedCell)`                                        | modifie une ligne par sa clé primaire                    |
| `db.DeleteRow(table, clé)`                                                     | supprime une ligne par sa clé primaire                   |
| `db.Exec(sql)`                                                                 | exécute une instruction SQL, renvoie un `SQLResult`      |
| `db.Explain(sql)`                                                              | renvoie le chemin d'accès d'un `SELECT`                  |
| `db.Close()`                                                                   | ferme la base                                            |

Exemple complet (compilé et exécuté ; il suffit que le module importe `dbonthego`) :

```go
package main

import (
	"fmt"
	"log"

	"dbonthego"
)

func main() {
	db, err := dbonthego.OpenWithStore("exemple.db", dbonthego.NewBTreeStore)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	err = db.CreateTable("users", []dbonthego.Column{
		{Name: "id", Type: dbonthego.TypeI64},
		{Name: "name", Type: dbonthego.TypeStr},
		{Name: "age", Type: dbonthego.TypeI64},
	}, []string{"id"})
	if err != nil {
		log.Fatal(err)
	}

	cell := func(v int64) dbonthego.Cell { return dbonthego.Cell{Type: dbonthego.TypeI64, I64: v} }
	text := func(s string) dbonthego.Cell { return dbonthego.Cell{Type: dbonthego.TypeStr, Str: []byte(s)} }

	db.InsertRow("users", []dbonthego.Cell{cell(1), text("alice"), cell(30)})
	db.InsertRow("users", []dbonthego.Cell{cell(2), text("bob"), cell(25)})
	db.CreateIndex("idx_age", "users", "age")

	rows, err := db.SelectValues("users", []string{"name"}, []dbonthego.Cond{
		{Column: "age", Op: dbonthego.OpGe, Value: cell(30)},
	})
	if err != nil {
		log.Fatal(err)
	}
	for _, r := range rows {
		fmt.Println(string(r[0].Str))
	}

	plan, _ := db.Explain("SELECT * FROM users WHERE age >= 30;")
	fmt.Println("plan :", plan)

	pk := []dbonthego.Cond{{Column: "id", Op: dbonthego.OpEq, Value: cell(2)}}
	ok, _ := db.UpdateRow("users", pk, []dbonthego.NamedCell{dbonthego.NewNamedCell("age", cell(26))})
	fmt.Println("update :", ok)
	ok, _ = db.DeleteRow("users", pk)
	fmt.Println("delete :", ok)

	r, err := db.Exec("SELECT * FROM users;")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(r.Header, len(r.Values), "ligne(s)")
}
```

Sortie :

```
alice
plan : index:idx_age
update : true
delete : true
[id name age] 1 ligne(s)
```

## Organisation du code

```
dbonthego.go          façade publique : alias de types et constructeurs (Open, OpenWithStore, ...)
cmd/dbonthego/        REPL (SQL + .compact)
internal/types/       Cell, Column, Cond, encodage de clé qui préserve l'ordre
internal/sql/         analyseur SQL récursif descendant, structures d'instructions
internal/storage/     journal (CRC32, fsync), KV (Apply, Get, Scan, Compact), stores B+tree / hash / tableau trié
internal/engine/      schémas, lignes, index secondaires, planificateur, Exec, API Go
tests/                tests en boîte noire de l'API publique et benchmarks
bench/                run.sh, plot.py, results.txt et graphiques .png
REPORT.md             rapport
```

## Tests

```sh
go test ./...          # tous les tests
go test -short ./...   # version plus rapide
```

Ils couvrent l'encodage des cellules, l'analyseur SQL, le journal (CRC, troncature, rejeu), les trois stores, la compaction, les index et le planificateur, ainsi que l'équivalence entre l'API Go et le SQL.

## Benchmarks

```sh
bench/run.sh              # tous les benchmarks
bench/run.sh -short       # arguments supplémentaires passés à go test
BENCH_TMPDIR=/chemin bench/run.sh
```

Le script exécute les benchmarks de `./tests/`, écrit `bench/results.txt` puis régénère les `bench/*.png` avec `bench/plot.py` (Python 3 + matplotlib). Les bases temporaires sont créées dans `BENCH_TMPDIR` (par défaut `$HOME/.cache`, de préférence sur un vrai disque pour que `fsync` soit réaliste). Attention : une exécution complète est longue et écrase `results.txt` et les graphiques.

Pour lancer un seul benchmark sans toucher aux résultats :

```sh
go test -run '^$' -bench 'BenchmarkCompaction' -benchtime 1x -short ./tests/
```

Les familles disponibles sont `BenchmarkStore`, `BenchmarkSecondaryIndex`, `BenchmarkRangeQuery`, `BenchmarkGroupCommit`, `BenchmarkCompaction` et `BenchmarkIndexMaintenance`.

## Rapport

[`REPORT.md`](REPORT.md) contient l'architecture, la justification des structures de données, les complexités théoriques, l'analyse des benchmarks (écarts avec la théorie) et les optimisations.
