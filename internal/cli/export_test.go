package cli

// Test-only seams. Schema idempotency has to be checked against production
// descriptors, and those live in command packages that import this one, so
// those tests live in the external cli_test package and read the helpers here.
var (
	GetAllSchemasForTest                     = getAllSchemas
	RegisterRegistrySchemaDescriptorsForTest = registerRegistrySchemaDescriptors
	RequestAcceptsClientTokenForTest         = requestAcceptsClientToken
	WithIdempotencyHintForTest               = withIdempotencyHint
)
