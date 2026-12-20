package projection

// projections maps a normalised technology name to its projection. The keys are the names the OpenMetadata and Amundsen importers receive, OpenMetadata service types and Amundsen database names, normalised; a new importer maps its own vendor's names onto these or adds an entry.
//
// Where Marmot has a native plugin for a technology the entry copies the provider and name levels that plugin's assets land on, read from the plugin and its end-to-end fixture, because a mismatch leaves two half populated assets instead of one. Otherwise it uses every level the engine has, so two same named tables in different databases stay apart, and models the technology as a native plugin should so the two land on one asset once a plugin is written.
var projections = map[string]Projection{
	// Relational databases
	"postgres":    {Provider: "PostgreSQL", Shape: ShapeFull, LegacyShape: ShapeName},
	"postgresql":  {Provider: "PostgreSQL", Shape: ShapeFull, LegacyShape: ShapeName},
	"mysql":       {Provider: "MySQL", Shape: ShapeSchemaName, LegacyShape: ShapeName, Group: GroupSchema},
	"mariadb":     {Provider: "MariaDB", Shape: ShapeSchemaName, LegacyShape: ShapeName, Group: GroupSchema},
	"mssql":       {Provider: "SQL Server", Shape: ShapeFull, LegacyShape: ShapeFull},
	"oracle":      {Provider: "Oracle", Shape: ShapeFull, LegacyShape: ShapeSchemaName, Group: GroupSchema},
	"db2":         {Provider: "Db2", Shape: ShapeFull, LegacyShape: ShapeFull},
	"clickhouse":  {Provider: "ClickHouse", Shape: ShapeSchemaName, LegacyShape: ShapeName, Group: GroupSchema},
	"singlestore": {Provider: "SingleStore", Shape: ShapeSchemaName, LegacyShape: ShapeName, Group: GroupSchema},
	"vertica":     {Provider: "Vertica", Shape: ShapeFull, LegacyShape: ShapeFull},
	"teradata":    {Provider: "Teradata", Shape: ShapeSchemaName, LegacyShape: ShapeSchemaName, Group: GroupSchema},
	"greenplum":   {Provider: "Greenplum", Shape: ShapeFull, LegacyShape: ShapeFull},
	"cockroach":   {Provider: "CockroachDB", Shape: ShapeFull, LegacyShape: ShapeFull},
	// Every SQLite database calls its only schema main, so grouping on it would join unrelated files under one asset.
	"sqlite": {Provider: "SQLite", Shape: ShapeDatabaseName, LegacyShape: ShapeName, Group: GroupNone},
	"exasol": {Provider: "Exasol", Shape: ShapeSchemaName, LegacyShape: ShapeSchemaName, Group: GroupSchema},

	// Cloud warehouses and lakehouses
	"snowflake": {Provider: "Snowflake", Shape: ShapeFull, LegacyShape: ShapeFull, ExternalTableType: "ExternalTable"},
	"bigquery":  {Provider: "BigQuery", Shape: ShapeFull, LegacyShape: ShapeName, Group: GroupSchema, GroupType: "Dataset", ExternalTableType: "ExternalTable"},
	"redshift":  {Provider: "Redshift", Shape: ShapeFull, LegacyShape: ShapeFull, ExternalTableType: "ExternalTable"},
	// Athena keeps no catalog of its own: it reads the Glue Data Catalog, which plugins/glue and plugins/athena both catalogue under the Glue provider.
	"athena": {Provider: "Glue", Shape: ShapeSchemaName, LegacyShape: ShapeName, Group: GroupSchema},
	// plugins/databricks catalogues a workspace's jobs and dashboards under Databricks and its tables and catalogs under Unity Catalog.
	"databricks": {Provider: "Databricks", TableProvider: "Unity Catalog", Shape: ShapeFull, LegacyShape: ShapeFull, GroupType: "Catalog"},
	// A Unity Catalog server can run without a Databricks workspace, and plugins/unitycatalog catalogues it under its own provider.
	"unitycatalog": {Provider: "Unity Catalog", Shape: ShapeFull, LegacyShape: ShapeFull, GroupType: "Catalog"},
	"azuresql":     {Provider: "SQL Server", Shape: ShapeFull, LegacyShape: ShapeFull},
	"synapse":      {Provider: "Azure Synapse", Shape: ShapeFull, LegacyShape: ShapeFull},
	"iceberg":      {Provider: "Iceberg", Shape: ShapeSchemaName, LegacyShape: ShapeName, Group: GroupSchema, GroupType: "Namespace"},
	// plugins/deltalake names a table by the last segment of its location, which has no schema in it.
	"deltalake": {Provider: "Delta Lake", Shape: ShapeName, LegacyShape: ShapeName, Group: GroupNone},
	"delta":     {Provider: "Delta Lake", Shape: ShapeName, LegacyShape: ShapeName, Group: GroupNone},
	// plugins/hive names a table database.table; catalogs put the Hive database at the schema level and a placeholder or an environment label above it.
	"hive":    {Provider: "Hive", Shape: ShapeSchemaName, LegacyShape: ShapeSchemaName, Group: GroupSchema},
	"impala":  {Provider: "Impala", Shape: ShapeSchemaName, LegacyShape: ShapeSchemaName, Group: GroupSchema},
	"trino":   {Provider: "Trino", Shape: ShapeFull, LegacyShape: ShapeFull, GroupType: "Catalog"},
	"presto":  {Provider: "Presto", Shape: ShapeFull, LegacyShape: ShapeFull, GroupType: "Catalog"},
	"dremio":  {Provider: "Dremio", Shape: ShapeFull, LegacyShape: ShapeFull, GroupType: "Catalog"},
	"glue":    {Provider: "Glue", Shape: ShapeSchemaName, LegacyShape: ShapeName, Group: GroupSchema},
	"doris":   {Provider: "Doris", Shape: ShapeSchemaName, LegacyShape: ShapeSchemaName, Group: GroupSchema},
	"druid":   {Provider: "Druid", Shape: ShapeSchemaName, LegacyShape: ShapeSchemaName, Group: GroupSchema},
	"pinotdb": {Provider: "Pinot", Shape: ShapeName, LegacyShape: ShapeName, Group: GroupNone},

	// Document, key-value and wide-column stores
	"mongodb":   {Provider: "MongoDB", Shape: ShapeSchemaName, LegacyShape: ShapeName, Group: GroupSchema, TableType: "Collection"},
	"dynamodb":  {Provider: "DynamoDB", Shape: ShapeName, LegacyShape: ShapeName, Group: GroupNone},
	"cassandra": {Provider: "Cassandra", Shape: ShapeSchemaName, LegacyShape: ShapeSchemaName, Group: GroupSchema, GroupType: "Keyspace"},
	"couchbase": {Provider: "Couchbase", Shape: ShapeFull, LegacyShape: ShapeFull, GroupType: "Bucket", TableType: "Collection"},

	// SaaS and application sources
	"salesforce":   {Provider: "Salesforce", Shape: ShapeName, LegacyShape: ShapeName, Group: GroupNone},
	"sas":          {Provider: "SAS", Shape: ShapeSchemaName, LegacyShape: ShapeSchemaName, Group: GroupSchema},
	"domodatabase": {Provider: "Domo", Shape: ShapeName, LegacyShape: ShapeName, Group: GroupNone, TableType: "Dataset"},

	// Search: plugins/elasticsearch and plugins/opensearch catalogue an index as a Table named by the bare index.
	"elasticsearch": {Provider: "Elasticsearch", Shape: ShapeName, LegacyShape: ShapeName, Group: GroupNone, IndexType: "Table"},
	"opensearch":    {Provider: "OpenSearch", Shape: ShapeName, LegacyShape: ShapeName, Group: GroupNone, IndexType: "Table"},

	// Messaging
	"kafka":    {Provider: "Kafka"},
	"redpanda": {Provider: "Kafka"},
	"kinesis":  {Provider: "Kinesis", TopicType: "Stream"},
	"pubsub":   {Provider: "GooglePubSub"},

	// Drives and file servers
	"googledrive": {Provider: "GoogleDrive"},
	"sharepoint":  {Provider: "SharePoint"},
	"sftp":        {Provider: "SFTP"},

	// Object storage
	"s3":   {Provider: "S3", ContainerType: "Bucket"},
	"gcs":  {Provider: "GCS", ContainerType: "Bucket"},
	"adls": {Provider: "AzureBlob"},

	// Orchestration, integration and transformation
	"airflow":                 {Provider: "Airflow"},
	"dbtcloud":                {Provider: "dbt Cloud"},
	"dagster":                 {Provider: "Dagster"},
	"fivetran":                {Provider: "Fivetran"},
	"airbyte":                 {Provider: "Airbyte"},
	"nifi":                    {Provider: "NiFi"},
	"spline":                  {Provider: "Spline"},
	"flink":                   {Provider: "Flink"},
	"matillion":               {Provider: "Matillion"},
	"stitch":                  {Provider: "Stitch"},
	"gluepipeline":            {Provider: "Glue"},
	"databrickspipeline":      {Provider: "Databricks"},
	"domopipeline":            {Provider: "Domo"},
	"wherescape":              {Provider: "WhereScape"},
	"ssis":                    {Provider: "SSIS"},
	"spark":                   {Provider: "Spark"},
	"openlineage":             {Provider: "OpenLineage"},
	"snowplow":                {Provider: "Snowplow"},
	"kafkaconnect":            {Provider: "Kafka Connect"},
	"kinesisfirehose":         {Provider: "Firehose"},
	"mulesoft":                {Provider: "MuleSoft"},
	"datafactory":             {Provider: "Azure Data Factory"},
	"microsoftfabricpipeline": {Provider: "Microsoft Fabric"},

	// Dashboards
	"looker":              {Provider: "Looker"},
	"tableau":             {Provider: "Tableau"},
	"powerbi":             {Provider: "Power BI"},
	"powerbireportserver": {Provider: "Power BI"},
	"superset":            {Provider: "Superset"},
	"metabase":            {Provider: "Metabase"},
	"redash":              {Provider: "Redash"},
	"mode":                {Provider: "Mode"},
	"quicksight":          {Provider: "QuickSight"},
	"lightdash":           {Provider: "Lightdash"},
	"qliksense":           {Provider: "Qlik"},
	"qlikcloud":           {Provider: "Qlik"},
	"sigma":               {Provider: "Sigma"},
	"microstrategy":       {Provider: "MicroStrategy"},
	"thoughtspot":         {Provider: "ThoughtSpot"},
	"domodashboard":       {Provider: "Domo"},
	"grafana":             {Provider: "Grafana"},
	"hex":                 {Provider: "Hex"},
	"ssrs":                {Provider: "SSRS"},

	// Machine learning
	"mlflow":    {Provider: "MLflow"},
	"sagemaker": {Provider: "SageMaker"},
	"vertexai":  {Provider: "Vertex AI"},

	// APIs
	"rest": {Provider: "OpenAPI"},

	// TimescaleDB is a PostgreSQL extension, and plugins/timescale catalogues it under the PostgreSQL provider.
	"timescale": {Provider: "PostgreSQL", Shape: ShapeFull, LegacyShape: ShapeName},
	"questdb":   {Provider: "QuestDB", Shape: ShapeName, LegacyShape: ShapeName, Group: GroupNone},
	"starrocks": {Provider: "StarRocks", Shape: ShapeSchemaName, LegacyShape: ShapeSchemaName, Group: GroupSchema},
	// Catalogs put the GCP project at the database level and the instance at the schema level; plugins/bigtable names a table instance.table under an Instance.
	"bigtable":        {Provider: "Bigtable", Shape: ShapeSchemaName, LegacyShape: ShapeSchemaName, Group: GroupSchema, GroupType: "Instance"},
	"saphana":         {Provider: "SAP HANA", Shape: ShapeFull, LegacyShape: ShapeFull},
	"saperp":          {Provider: "SAP ERP", Shape: ShapeName, LegacyShape: ShapeName, Group: GroupNone},
	"iomete":          {Provider: "IOMETE", Shape: ShapeFull, LegacyShape: ShapeFull, GroupType: "Catalog"},
	"microsoftfabric": {Provider: "Microsoft Fabric", Shape: ShapeFull, LegacyShape: ShapeFull},
	"burstiq":         {Provider: "BurstIQ", Shape: ShapeName, LegacyShape: ShapeName, Group: GroupNone},
	// A data lake service reads files out of object storage, so its objects are addressed by bucket and key, and it makes no Bucket asset that would shadow the one the S3 and GCS plugins make.
	"datalake": {Provider: "Data Lake", Shape: ShapeBucketKey, LegacyShape: ShapeBucketKey, Group: GroupNone},
}
