// Package projection maps a technology named by an external catalog, such as an OpenMetadata service type or an Amundsen database name, onto the provider and MRN that Marmot's own plugin for that technology produces, so an asset a catalog importer emits merges with the native one instead of duplicating it.
//
// A catalog describes systems that live elsewhere: a table it lists under a PostgreSQL connection is a PostgreSQL table, so an importer names it the way plugins/postgresql does. Every importer looks the technology up with Lookup, then builds the asset's MRN from the levels of its qualified name with Projection.TableMRN or Projection.TablePath:
//
//	p, _ := projection.Lookup("Postgres")
//	m := p.TableMRN("Table", "shop", "public", "orders") // mrn://asset/table/postgresql/shop.public.orders
//
// Levels are always passed as database, schema and name, outermost first. An importer whose catalog calls them something else maps them onto those three, for example an Amundsen cluster onto the database. A level the catalog does not have is passed as an empty string.
package projection

import (
	"strings"

	"github.com/marmotdata/plugin-sdk/mrn"
)

// Shape says which levels of a qualified name make up an asset's MRN name.
type Shape int

const (
	// ShapeFull is database, schema and name.
	ShapeFull Shape = iota
	// ShapeSchemaName is schema and name, for engines whose catalogs give them a database level that is a placeholder or that Marmot does not address by.
	ShapeSchemaName
	// ShapeDatabaseName is database and name, for engines with no schema level.
	ShapeDatabaseName
	// ShapeName is the name alone, for engines with one flat namespace or named by an account or project the plugin takes as config.
	ShapeName
	// ShapeBucketKey is a bucket at the schema level and an object key as the name; its legacy name joins them with a slash, the way object stores address data.
	ShapeBucketKey
)

// Group says which level of a qualified name becomes the asset that contains a technology's tables.
type Group int

const (
	// GroupDatabase groups tables under the database level, named by the database alone.
	GroupDatabase Group = iota
	// GroupSchema groups tables under the schema level, named by the table path without the table.
	GroupSchema
	// GroupNone makes no container asset, because the level that would hold it means nothing or belongs to another plugin.
	GroupNone
)

// Projection is how one technology maps onto Marmot's vocabulary. Lookup fills in every default, so no field it returns is empty except TableTypes.
type Projection struct {
	// Provider is the exact provider string the technology's own plugin puts in its Providers, used verbatim: a synonym or a slugged form would file one asset twice.
	Provider string

	// TableProvider is the provider of the technology's tables, views and their container, when its plugin catalogues them under another provider than the rest, as plugins/databricks does with Unity Catalog. Lookup sets it to Provider when the two are the same.
	TableProvider string

	// Shape is which levels of a table, view or routine's qualified name make up its MRN name, following the technology's own plugin.
	Shape Shape

	// LegacyShape is the shape earlier importer releases named tables by, when native plugins named a table by its bare name, kept so an importer can list the old MRN in PreviousMRNs.
	LegacyShape Shape

	// Group is the level whose asset contains the tables.
	Group Group

	// GroupType is the asset type of that container: Database unless the technology calls it a Dataset, Catalog, Namespace, Keyspace, Bucket or Instance.
	GroupType string

	// TableType is the asset type of an ordinary table: Table unless the technology calls it something else, such as a Collection.
	TableType string

	// ExternalTableType is the asset type of an external table: Table unless the technology's plugin types it ExternalTable.
	ExternalTableType string

	// ContainerType is the asset type of a top-level storage container: Container unless the technology calls it a Bucket.
	ContainerType string

	// IndexType is the asset type of a search index: Index unless the technology's plugin catalogues indices as tables.
	IndexType string

	// TopicType is the asset type of a messaging topic: Topic unless the technology's plugin calls it a Stream.
	TopicType string
}

// Lookup returns the projection for a technology and whether it is known. The name is matched ignoring case, spaces, hyphens and underscores, so "Mysql", "mysql" and "MySQL" are one technology. An unknown technology keeps its own trimmed name as the provider with every level in its MRN name, and an importer that wants another fallback checks the second result.
func Lookup(technology string) (Projection, bool) {
	p, ok := projections[normalise(technology)]
	if !ok {
		p = Projection{Provider: strings.TrimSpace(technology)}
	}
	if p.TableProvider == "" {
		p.TableProvider = p.Provider
	}
	p.GroupType = orDefault(p.GroupType, "Database")
	p.TableType = orDefault(p.TableType, "Table")
	p.ExternalTableType = orDefault(p.ExternalTableType, "Table")
	p.ContainerType = orDefault(p.ContainerType, "Container")
	p.IndexType = orDefault(p.IndexType, "Index")
	p.TopicType = orDefault(p.TopicType, "Topic")
	return p, ok
}

// TablePath returns the levels of a table, view or routine's MRN name, outermost first, with empty levels left out.
func (p Projection) TablePath(database, schema, name string) []string {
	return shapePath(p.Shape, database, schema, name)
}

// TableMRN returns the MRN the technology's own plugin gives a table, view or routine of the given asset type. It carries no zone; an importer that knows one adds it with WithZone or WithHost.
func (p Projection) TableMRN(assetType, database, schema, name string) mrn.MRN {
	return mrn.Asset(assetType, p.TableProvider, p.TablePath(database, schema, name)...)
}

// GroupPath returns the levels of the MRN name of the asset that contains a table, which has type GroupType and provider TableProvider. It is nil for GroupNone or when the level is empty.
func (p Projection) GroupPath(database, schema string) []string {
	switch p.Group {
	case GroupDatabase:
		return nonEmpty(database)
	case GroupSchema:
		if path := p.TablePath(database, schema, ""); len(path) > 0 {
			return path
		}
		return nonEmpty(schema)
	default:
		return nil
	}
}

// LegacyName returns the single string earlier importer releases built a table's MRN name from, with levels joined by dots and never quoted, for listing in PreviousMRNs.
func (p Projection) LegacyName(database, schema, name string) string {
	if p.LegacyShape == ShapeBucketKey {
		return strings.Join(nonEmpty(schema, name), "/")
	}
	return strings.Join(shapePath(p.LegacyShape, database, schema, name), ".")
}

func shapePath(s Shape, database, schema, name string) []string {
	switch s {
	case ShapeSchemaName, ShapeBucketKey:
		return nonEmpty(schema, name)
	case ShapeDatabaseName:
		return nonEmpty(database, name)
	case ShapeName:
		return nonEmpty(name)
	default:
		return nonEmpty(database, schema, name)
	}
}

func nonEmpty(levels ...string) []string {
	kept := make([]string, 0, len(levels))
	for _, l := range levels {
		if l != "" {
			kept = append(kept, l)
		}
	}
	return kept
}

func orDefault(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

// normalise is the form technology names are matched in: lower case with spaces, hyphens and underscores removed.
func normalise(technology string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case ' ', '-', '_', '\t':
			return -1
		}
		return r
	}, strings.ToLower(strings.TrimSpace(technology)))
}
