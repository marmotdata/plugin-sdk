package projection

import (
	"strings"
	"testing"

	"github.com/marmotdata/plugin-sdk/mrn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The MRN a table gets is the whole contract of this package: it decides whether an asset a catalog importer emits is the asset the technology's own Marmot plugin discovers or a duplicate of it. Each case cites the native plugin or end-to-end fixture it copies; when a plugin and this table disagree, the plugin wins and this table changes.
func TestTableMRNMatchesTheNativePlugin(t *testing.T) {
	tests := []struct {
		technology               string
		assetType                string
		database, schema, object string
		want                     string
		authority                string
	}{
		{"Postgres", "Table", "pgshop", "sales", "customers", "mrn://asset/table/postgresql/pgshop.sales.customers", "test/e2e/plugins/postgresql"},
		{"postgresql", "Table", "pgshop", "sales", "customers", "mrn://asset/table/postgresql/pgshop.sales.customers", "Amundsen writes both spellings"},
		{"Mysql", "Table", "default", "shop", "orders", "mrn://asset/table/mysql/shop.orders", "test/e2e/plugins/mysql: a catalog's database level for MySQL is a placeholder"},
		{"MariaDB", "Table", "default", "shop", "orders", "mrn://asset/table/mariadb/shop.orders", "test/e2e/plugins/mariadb"},
		{"Clickhouse", "Table", "default", "shop", "orders", "mrn://asset/table/clickhouse/shop.orders", "test/e2e/plugins/clickhouse"},
		{"Mssql", "Table", "shop", "sales", "orders", "mrn://asset/table/sql-server/shop.sales.orders", "test/e2e/plugins/mssql"},
		{"Oracle", "Table", "freepdb1", "shop", "customers", "mrn://asset/table/oracle/freepdb1.shop.customers", "test/e2e/plugins/oracle"},
		{"Snowflake", "Table", "analytics", "mart", "orders", "mrn://asset/table/snowflake/analytics.mart.orders", "test/e2e/plugins/snowflake"},
		{"Redshift", "Table", "analytics", "public", "customers", "mrn://asset/table/redshift/analytics.public.customers", "test/e2e/plugins/redshift"},
		{"BigQuery", "Table", "e2e-project", "sales", "orders", "mrn://asset/table/bigquery/e2e-project.sales.orders", "test/e2e/plugins/bigquery"},
		{"Glue", "Table", "awsdatacatalog", "e2e_lake", "orders", "mrn://asset/table/glue/e2e_lake.orders", "test/e2e/plugins/glue"},
		{"Athena", "Table", "awsdatacatalog", "e2e_lake", "orders", "mrn://asset/table/glue/e2e_lake.orders", "plugins/athena catalogues tables under Glue"},
		{"Hive", "Table", "default", "shop", "orders", "mrn://asset/table/hive/shop.orders", "test/e2e/plugins/hive"},
		{"Iceberg", "Table", "default", "shop", "orders", "mrn://asset/table/iceberg/shop.orders", "test/e2e/plugins/iceberg"},
		{"DeltaLake", "Table", "default", "ns", "orders", "mrn://asset/table/delta-lake/orders", "test/e2e/plugins/deltalake: the directory name"},
		{"delta", "Table", "prod", "sales", "orders", "mrn://asset/table/delta-lake/orders", "Amundsen's spelling"},
		{"Trino", "Table", "lake", "shop", "orders", "mrn://asset/table/trino/lake.shop.orders", "test/e2e/plugins/trino"},
		{"Presto", "Table", "memory", "shop", "orders", "mrn://asset/table/presto/memory.shop.orders", "test/e2e/plugins/presto"},
		{"Dremio", "Table", "shop_pg", "sales", "orders", "mrn://asset/table/dremio/shop_pg.sales.orders", "test/e2e/plugins/dremio"},
		{"Databricks", "Table", "shop", "sales", "customers", "mrn://asset/table/unity-catalog/shop.sales.customers", "plugins/databricks: tables under Unity Catalog"},
		{"UnityCatalog", "Table", "shop", "sales", "customers", "mrn://asset/table/unity-catalog/shop.sales.customers", "test/e2e/plugins/unitycatalog"},
		{"MongoDB", "Collection", "default", "shop", "customers", "mrn://asset/collection/mongodb/shop.customers", "test/e2e/plugins/mongodb"},
		{"Cassandra", "Table", "default", "shop", "orders", "mrn://asset/table/cassandra/shop.orders", "test/e2e/plugins/cassandra"},
		{"Couchbase", "Collection", "shop", "sales", "orders", "mrn://asset/collection/couchbase/shop.sales.orders", "test/e2e/plugins/couchbase"},
		{"Doris", "Table", "default", "shop", "orders", "mrn://asset/table/doris/shop.orders", "test/e2e/plugins/doris"},
		{"StarRocks", "Table", "default", "shop", "orders", "mrn://asset/table/starrocks/shop.orders", "test/e2e/plugins/starrocks"},
		{"Cockroach", "Table", "shop", "public", "customers", "mrn://asset/table/cockroachdb/shop.public.customers", "test/e2e/plugins/cockroachdb"},
		{"SQLite", "Table", "shop", "main", "orders", "mrn://asset/table/sqlite/shop.orders", "test/e2e/plugins/sqlite"},
		{"BigTable", "Table", "my-project", "e2e-inst", "events", "mrn://asset/table/bigtable/e2e-inst.events", "test/e2e/plugins/bigtable"},
		{"DynamoDB", "Table", "default", "default", "e2e-orders", "mrn://asset/table/dynamodb/e2e-orders", "test/e2e/plugins/dynamodb"},
		{"PinotDB", "Table", "default", "default", "events", "mrn://asset/table/pinot/events", "test/e2e/plugins/pinot"},
		{"QuestDB", "Table", "default", "default", "trades", "mrn://asset/table/questdb/trades", "test/e2e/plugins/questdb"},
		{"ElasticSearch", "Table", "prod", "default", "orders", "mrn://asset/table/elasticsearch/orders", "test/e2e/plugins/elasticsearch"},
		{"OpenSearch", "Table", "", "", "orders", "mrn://asset/table/opensearch/orders", "test/e2e/plugins/opensearch"},
		{"Timescale", "Table", "tsshop", "public", "conditions", "mrn://asset/table/postgresql/tsshop.public.conditions", "test/e2e/plugins/timescale"},
	}

	for _, tt := range tests {
		t.Run(tt.technology, func(t *testing.T) {
			p, ok := Lookup(tt.technology)
			require.True(t, ok)
			assert.Equal(t, tt.want, p.TableMRN(tt.assetType, tt.database, tt.schema, tt.object).String(), tt.authority)
		})
	}
}

// The group asset's MRN must match the container the native plugin makes, or the CONTAINS edge points at an asset nobody else has.
func TestGroupMatchesTheNativeContainer(t *testing.T) {
	tests := []struct {
		technology       string
		database, schema string
		want             string
	}{
		{"Postgres", "pgshop", "sales", "mrn://asset/database/postgresql/pgshop"},
		{"Mysql", "default", "shop", "mrn://asset/database/mysql/shop"},
		{"Oracle", "freepdb1", "shop", "mrn://asset/database/oracle/freepdb1.shop"},
		{"BigQuery", "e2e-project", "sales", "mrn://asset/dataset/bigquery/e2e-project.sales"},
		{"Athena", "awsdatacatalog", "e2e_lake", "mrn://asset/database/glue/e2e_lake"},
		{"Hive", "default", "sales", "mrn://asset/database/hive/sales"},
		{"Cassandra", "default", "shop", "mrn://asset/keyspace/cassandra/shop"},
		{"Iceberg", "default", "shop", "mrn://asset/namespace/iceberg/shop"},
		{"Couchbase", "shop", "sales", "mrn://asset/bucket/couchbase/shop"},
		{"BigTable", "my-project", "e2e-inst", "mrn://asset/instance/bigtable/e2e-inst"},
		{"Databricks", "shop", "sales", "mrn://asset/catalog/unity-catalog/shop"},
		{"UnityCatalog", "shop", "sales", "mrn://asset/catalog/unity-catalog/shop"},
		{"Trino", "lake", "shop", "mrn://asset/catalog/trino/lake"},
	}

	for _, tt := range tests {
		t.Run(tt.technology, func(t *testing.T) {
			p, _ := Lookup(tt.technology)
			path := p.GroupPath(tt.database, tt.schema)
			require.NotEmpty(t, path)
			assert.Equal(t, tt.want, mrn.Asset(p.GroupType, p.TableProvider, path...).String())
		})
	}
}

func TestGroupPath(t *testing.T) {
	tests := []struct {
		name             string
		technology       string
		database, schema string
		wantGroup        Group
		want             []string
	}{
		{"postgres groups by database", "Postgres", "shop", "public", GroupDatabase, []string{"shop"}},
		{"mysql groups by schema because its database level is a placeholder", "Mysql", "default", "shop", GroupSchema, []string{"shop"}},
		{"bigquery groups by dataset", "BigQuery", "proj", "analytics", GroupSchema, []string{"proj", "analytics"}},
		{"oracle", "Oracle", "default", "hr", GroupSchema, []string{"default", "hr"}},
		{"teradata", "Teradata", "default", "hr", GroupSchema, []string{"hr"}},
		{"exasol", "Exasol", "default", "hr", GroupSchema, []string{"hr"}},
		{"sqlite makes no container", "SQLite", "shop", "main", GroupNone, nil},
		{"a data lake leaves buckets to the object store plugins", "Datalake", "default", "raw", GroupNone, nil},
		{"pinot is flat", "PinotDB", "default", "default", GroupNone, nil},
		{"an empty database gives no container", "Postgres", "", "public", GroupDatabase, []string{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, _ := Lookup(tt.technology)
			assert.Equal(t, tt.wantGroup, p.Group)
			assert.Equal(t, tt.want, p.GroupPath(tt.database, tt.schema))
		})
	}
}

func TestGroupType(t *testing.T) {
	tests := map[string]string{
		"Postgres":     "Database",
		"Athena":       "Database",
		"Hive":         "Database",
		"BigQuery":     "Dataset",
		"Cassandra":    "Keyspace",
		"BigTable":     "Instance",
		"Iceberg":      "Namespace",
		"Couchbase":    "Bucket",
		"UnityCatalog": "Catalog",
		"Databricks":   "Catalog",
		"Trino":        "Catalog",
	}
	for technology, want := range tests {
		t.Run(technology, func(t *testing.T) {
			p, _ := Lookup(technology)
			assert.Equal(t, want, p.GroupType)
		})
	}
}

// LegacyName is the single string earlier OpenMetadata and Amundsen releases named a table by, which an importer lists in PreviousMRNs. The cases are every legacy name the two importers' own tests pinned before the table moved here; Amundsen's cluster is passed as the database.
func TestLegacyName(t *testing.T) {
	tests := []struct {
		name                     string
		technology               string
		database, schema, object string
		want                     string
	}{
		{"postgres is bare", "Postgres", "shop", "public", "orders", "orders"},
		{"amundsen postgres is bare", "postgres", "prod", "public", "orders", "orders"},
		{"mysql is bare", "Mysql", "default", "shop", "orders", "orders"},
		{"amundsen mysql is bare", "mysql", "prod", "shop", "orders", "orders"},
		{"mariadb is bare", "mariadb", "prod", "shop", "orders", "orders"},
		{"singlestore is bare", "SingleStore", "default", "shop", "orders", "orders"},
		{"bigquery is bare", "BigQuery", "my-project", "analytics", "orders", "orders"},
		{"amundsen bigquery is bare", "bigquery", "my-project", "analytics", "orders", "orders"},
		{"mongodb is bare", "MongoDB", "default", "shop", "orders", "orders"},
		{"clickhouse is bare", "Clickhouse", "default", "analytics", "events", "events"},
		{"amundsen clickhouse is bare", "clickhouse", "prod", "shop", "orders", "orders"},
		{"glue is bare", "Glue", "catalog", "analytics", "orders", "orders"},
		{"athena is glue", "Athena", "awsdatacatalog", "analytics", "customer_events", "customer_events"},
		{"iceberg is bare", "Iceberg", "catalog", "analytics", "events", "events"},
		{"delta lake is bare", "DeltaLake", "catalog", "analytics", "events", "events"},
		{"amundsen delta is bare", "delta", "prod", "sales", "orders", "orders"},
		{"dynamodb is bare", "DynamoDB", "default", "default", "orders", "orders"},
		{"timescale is postgres", "Timescale", "iot", "public", "metrics", "metrics"},
		{"pinot is flat", "PinotDB", "default", "default", "events", "events"},
		{"sqlite is bare", "SQLite", "default", "main", "orders", "orders"},
		{"elasticsearch is bare", "elasticsearch", "prod", "default", "orders", "orders"},
		{"hive is database.table", "Hive", "default", "sales", "orders", "sales.orders"},
		{"amundsen hive leaves the cluster out", "hive", "gold", "sales", "orders", "sales.orders"},
		{"druid is schema qualified", "Druid", "default", "druid", "wikipedia", "druid.wikipedia"},
		{"amundsen druid", "druid", "prod", "druid", "orders", "druid.orders"},
		{"cassandra is keyspace qualified", "cassandra", "prod", "shop", "orders", "shop.orders"},
		{"oracle has no database level", "Oracle", "default", "hr", "employees", "hr.employees"},
		{"teradata has no database level", "Teradata", "default", "hr", "employees", "hr.employees"},
		{"exasol has no database level", "Exasol", "default", "hr", "employees", "hr.employees"},
		{"bigtable keeps the instance", "BigTable", "my-project", "prod", "events", "prod.events"},
		{"snowflake keeps every level", "Snowflake", "sales", "public", "orders", "sales.public.orders"},
		{"amundsen snowflake folds the cluster into the database", "snowflake", "analytics", "public", "orders", "analytics.public.orders"},
		{"redshift keeps every level", "redshift", "warehouse", "public", "orders", "warehouse.public.orders"},
		{"presto keeps the catalog", "presto", "hive", "sales", "orders", "hive.sales.orders"},
		{"trino keeps the catalog", "trino", "hive", "sales", "orders", "hive.sales.orders"},
		{"unity catalog keeps every level", "UnityCatalog", "shop", "sales", "orders", "shop.sales.orders"},
		{"couchbase keeps the bucket", "Couchbase", "travel", "inventory", "airline", "travel.inventory.airline"},
		{"a data lake object is bucket and key", "Datalake", "default", "raw", "events.parquet", "raw/events.parquet"},
		{"an unknown technology keeps every level", "SomeNewWarehouse", "db", "schema", "orders", "db.schema.orders"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, _ := Lookup(tt.technology)
			assert.Equal(t, tt.want, p.LegacyName(tt.database, tt.schema, tt.object))
		})
	}
}

// A Trino catalog binds to one database, so plugins/trino names these schema.table, but an importer reads whole accounts and must keep the database to stop two databases colliding.
func TestWarehousesKeepTheDatabase(t *testing.T) {
	for _, technology := range []string{"Snowflake", "Redshift", "Mssql", "Databricks", "Trino", "Presto"} {
		t.Run(technology, func(t *testing.T) {
			p, _ := Lookup(technology)
			assert.Equal(t, "db.schema.orders", p.LegacyName("db", "schema", "orders"))
			assert.Equal(t, []string{"db", "schema", "orders"}, p.TablePath("db", "schema", "orders"))
			assert.NotEqual(t, p.TableMRN("Table", "prod", "public", "orders"), p.TableMRN("Table", "staging", "public", "orders"))
		})
	}
}

// A container asset is named by its own level, so a table grouped under the schema must not carry the database in its legacy name, or the container stops being a prefix of its tables.
func TestGroupedLegacyNamesNeverCarryTheLevelAboveTheirContainer(t *testing.T) {
	for key, p := range projections {
		if p.Group != GroupSchema {
			continue
		}
		got := p.LegacyName("theDatabase", "theContainer", "orders")
		assert.NotContains(t, got, "theDatabase", "%s groups tables under the schema, so its legacy name %q must not hold the database", key, got)
	}
}

func TestProvider(t *testing.T) {
	tests := []struct {
		technology    string
		provider      string
		tableProvider string
	}{
		{"Postgres", "PostgreSQL", "PostgreSQL"},
		{"postgresql", "PostgreSQL", "PostgreSQL"},
		{"Timescale", "PostgreSQL", "PostgreSQL"},
		{"Mysql", "MySQL", "MySQL"},
		{"Mssql", "SQL Server", "SQL Server"},
		{"AzureSQL", "SQL Server", "SQL Server"},
		{"Athena", "Glue", "Glue"},
		{"GluePipeline", "Glue", "Glue"},
		{"Databricks", "Databricks", "Unity Catalog"},
		{"DatabricksPipeline", "Databricks", "Databricks"},
		{"UnityCatalog", "Unity Catalog", "Unity Catalog"},
		{"DeltaLake", "Delta Lake", "Delta Lake"},
		{"ElasticSearch", "Elasticsearch", "Elasticsearch"},
		{"Kafka", "Kafka", "Kafka"},
		{"Redpanda", "Kafka", "Kafka"},
		{"KafkaConnect", "Kafka Connect", "Kafka Connect"},
		{"PubSub", "GooglePubSub", "GooglePubSub"},
		{"PinotDB", "Pinot", "Pinot"},
		{"DomoDatabase", "Domo", "Domo"},
		{"DomoDashboard", "Domo", "Domo"},
		{"DomoPipeline", "Domo", "Domo"},
		{"PowerBI", "Power BI", "Power BI"},
		{"PowerBIReportServer", "Power BI", "Power BI"},
		{"DBTCloud", "dbt Cloud", "dbt Cloud"},
		{"Rest", "OpenAPI", "OpenAPI"},
		{"superset", "Superset", "Superset"},
		{"mode", "Mode", "Mode"},
		{"redash", "Redash", "Redash"},
		{"tableau", "Tableau", "Tableau"},
		{"looker", "Looker", "Looker"},
		{"metabase", "Metabase", "Metabase"},
		{"grafana", "Grafana", "Grafana"},
	}
	for _, tt := range tests {
		t.Run(tt.technology, func(t *testing.T) {
			p, ok := Lookup(tt.technology)
			require.True(t, ok)
			assert.Equal(t, tt.provider, p.Provider)
			assert.Equal(t, tt.tableProvider, p.TableProvider)
		})
	}
}

func TestAssetTypes(t *testing.T) {
	tests := []struct {
		technology                               string
		table, external, container, index, topic string
	}{
		{"Postgres", "Table", "Table", "Container", "Index", "Topic"},
		{"MongoDB", "Collection", "Table", "Container", "Index", "Topic"},
		{"Couchbase", "Collection", "Table", "Container", "Index", "Topic"},
		{"DomoDatabase", "Dataset", "Table", "Container", "Index", "Topic"},
		{"Snowflake", "Table", "ExternalTable", "Container", "Index", "Topic"},
		{"Redshift", "Table", "ExternalTable", "Container", "Index", "Topic"},
		{"BigQuery", "Table", "ExternalTable", "Container", "Index", "Topic"},
		{"S3", "Table", "Table", "Bucket", "Index", "Topic"},
		{"GCS", "Table", "Table", "Bucket", "Index", "Topic"},
		{"ADLS", "Table", "Table", "Container", "Index", "Topic"},
		{"ElasticSearch", "Table", "Table", "Container", "Table", "Topic"},
		{"OpenSearch", "Table", "Table", "Container", "Table", "Topic"},
		{"Solr", "Table", "Table", "Container", "Index", "Topic"},
		{"Kinesis", "Table", "Table", "Container", "Index", "Stream"},
		{"Kafka", "Table", "Table", "Container", "Index", "Topic"},
		{"Redpanda", "Table", "Table", "Container", "Index", "Topic"},
		{"PubSub", "Table", "Table", "Container", "Index", "Topic"},
	}
	for _, tt := range tests {
		t.Run(tt.technology, func(t *testing.T) {
			p, _ := Lookup(tt.technology)
			assert.Equal(t, tt.table, p.TableType, "table")
			assert.Equal(t, tt.external, p.ExternalTableType, "external table")
			assert.Equal(t, tt.container, p.ContainerType, "container")
			assert.Equal(t, tt.index, p.IndexType, "index")
			assert.Equal(t, tt.topic, p.TopicType, "topic")
		})
	}
}

func TestKinesisStreamMatchesTheKinesisPlugin(t *testing.T) {
	p, _ := Lookup("Kinesis")
	assert.Equal(t, mrn.New("Stream", "Kinesis", "orders"), mrn.New(p.TopicType, p.Provider, "orders"))
}

func TestLookupNormalisesTheName(t *testing.T) {
	for _, name := range []string{"Postgres", "postgres", "  Postgres ", "POSTGRES"} {
		p, ok := Lookup(name)
		assert.True(t, ok, name)
		assert.Equal(t, "PostgreSQL", p.Provider, name)
	}
	for _, name := range []string{"UnityCatalog", "unity_catalog", "unity-catalog", "Unity Catalog"} {
		p, ok := Lookup(name)
		assert.True(t, ok, name)
		assert.Equal(t, "Unity Catalog", p.Provider, name)
	}
}

func TestUnknownTechnologyKeepsItsOwnName(t *testing.T) {
	for _, name := range []string{"SomeNewWarehouse", "CustomMessaging", "CustomDatabase", "CustomDashboard"} {
		t.Run(name, func(t *testing.T) {
			p, ok := Lookup("  " + name + " ")
			assert.False(t, ok)
			assert.Equal(t, name, p.Provider)
			assert.Equal(t, name, p.TableProvider)
			assert.Equal(t, ShapeFull, p.Shape)
			assert.Equal(t, "Database", p.GroupType)
			assert.Equal(t, "mrn://asset/table/"+strings.ToLower(name)+"/db.schema.orders", p.TableMRN("Table", "db", "schema", "orders").String())
		})
	}
}

func TestUnknownTechnologyDropsEmptyLevels(t *testing.T) {
	p, _ := Lookup("questdb-fork")
	assert.Equal(t, []string{"public", "orders"}, p.TablePath("", "public", "orders"))
	assert.Equal(t, "orders", p.LegacyName("", "", "orders"))
}

// A key nothing ever sends silently never applies, and the asset falls through to the default.
func TestKeysAreNormalised(t *testing.T) {
	for key := range projections {
		assert.Equal(t, normalise(key), key)
	}
	_, ok := Lookup("Pulsar")
	assert.False(t, ok, "OpenMetadata has no Pulsar service")
}

func TestEveryEntryIsComplete(t *testing.T) {
	for key := range projections {
		p, ok := Lookup(key)
		require.True(t, ok, key)
		for field, v := range map[string]string{
			"Provider": p.Provider, "TableProvider": p.TableProvider, "GroupType": p.GroupType, "TableType": p.TableType,
			"ExternalTableType": p.ExternalTableType, "ContainerType": p.ContainerType, "IndexType": p.IndexType, "TopicType": p.TopicType,
		} {
			assert.NotEmpty(t, v, "%s: %s", key, field)
		}
	}
}

// A provider is used verbatim in the MRN, which replaces its space with a dash, and must match the native plugin's Providers entry with the space. Pinned so a new spaced provider is a deliberate act.
func TestProvidersWithASpace(t *testing.T) {
	spaced := map[string]bool{}
	for key := range projections {
		p, _ := Lookup(key)
		for _, provider := range []string{p.Provider, p.TableProvider} {
			if strings.Contains(provider, " ") {
				spaced[provider] = true
			}
		}
	}
	assert.Equal(t, map[string]bool{
		"Delta Lake":         true,
		"SQL Server":         true,
		"Azure Synapse":      true,
		"Vertex AI":          true,
		"Data Lake":          true,
		"SAP HANA":           true,
		"SAP ERP":            true,
		"Microsoft Fabric":   true,
		"Azure Data Factory": true,
		"Unity Catalog":      true,
		"Power BI":           true,
		"Kafka Connect":      true,
		"dbt Cloud":          true,
	}, spaced)

	p, _ := Lookup("DeltaLake")
	assert.Equal(t, "mrn://asset/table/delta-lake/orders", p.TableMRN("Table", "", "", "orders").String())
}

// plugins/trino maps each connector onto the native provider and the levels its plugin names a table by (connectorMap in plugins/trino/trino/mapping.go), taking the database from its catalog_map; wherever both cover a technology they must agree.
func TestAgreesWithTheTrinoPlugin(t *testing.T) {
	const (
		dbSchemaTable = "shop.public.orders"
		schemaTable   = "public.orders"
		tableOnly     = "orders"
	)
	trino := map[string]struct{ provider, name string }{
		"Postgres":      {"PostgreSQL", dbSchemaTable},
		"Mysql":         {"MySQL", schemaTable},
		"MariaDB":       {"MariaDB", schemaTable},
		"Mssql":         {"SQL Server", dbSchemaTable},
		"Oracle":        {"Oracle", dbSchemaTable},
		"Clickhouse":    {"ClickHouse", schemaTable},
		"SingleStore":   {"SingleStore", schemaTable},
		"Redshift":      {"Redshift", dbSchemaTable},
		"Snowflake":     {"Snowflake", dbSchemaTable},
		"BigQuery":      {"BigQuery", dbSchemaTable},
		"Iceberg":       {"Iceberg", schemaTable},
		"DeltaLake":     {"Delta Lake", tableOnly},
		"Hive":          {"Hive", schemaTable},
		"MongoDB":       {"MongoDB", schemaTable},
		"Cassandra":     {"Cassandra", schemaTable},
		"ElasticSearch": {"Elasticsearch", tableOnly},
		"OpenSearch":    {"OpenSearch", tableOnly},
		"Druid":         {"Druid", schemaTable},
		"PinotDB":       {"Pinot", tableOnly},
	}
	for technology, want := range trino {
		t.Run(technology, func(t *testing.T) {
			p, _ := Lookup(technology)
			assert.Equal(t, mrn.Asset("Table", want.provider, mrn.SplitPath(want.name)...), p.TableMRN("Table", "shop", "public", "orders"))
		})
	}
}
