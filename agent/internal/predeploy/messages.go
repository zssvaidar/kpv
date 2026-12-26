package predeploy

// The fixed sentences the checks answer with, one per cause. They never
// quote a credential value, a file's content, an absolute path or any
// other value out of the document: the validator's own localized message
// is not passed through, because keywords such as enum, pattern and
// const can echo the offending value.
const (
	messageRequired          = "a required field is missing"
	messageType              = "a field is not the type the schema requires"
	messageEnum              = "a field is not one of the allowed values"
	messagePattern           = "a field does not match the required pattern"
	messageMinLength         = "a field is shorter than the schema allows"
	messageMaxLength         = "a field is longer than the schema allows"
	messageMinimum           = "a field is less than the schema allows"
	messageMaximum           = "a field is greater than the schema allows"
	messageConst             = "a field is not the value the schema requires"
	messageMinItems          = "a list has fewer items than the schema allows"
	messageUniqueItems       = "a list repeats a value"
	messageAdditional        = "an unknown field is present"
	messageUniqueBy          = "two blocks share an identifier"
	messageSchema            = "the pipeline does not match the pipeline schema"
	messageSchemaUnchecked   = "the pipeline could not be checked against the pipeline schema"
	messageNoCustomCode      = "this custom-code step names no custom code file"
	messageNoEntrypoint      = "this custom-code step names no entrypoint"
	messageGeneratedCode     = "the custom code file this step names is under generated/, which belongs to the tool"
	messagePipelineFile      = "the custom code file this step names is the pipeline's own pipeline.yaml"
	messageWrongExtension    = "the custom code file this step names does not have the extension of the pipeline's language"
	messageGoEntrypoint      = "this custom-code step's entrypoint does not start with an upper-case letter, which Go needs"
	messageNoDeadLetterTopic = "this validate step routes invalid messages to a dead-letter topic but names none"
	messageBadExpression     = "an expression in this step does not parse"
	messageBadFieldPath      = "a field path in this step does not parse"
)

// The connection sentences. A connection name, a value and a path are never
// in one; the one variable part, in the two that end with a variable, is a
// KPV_ variable name from #89's table, which connectionenv takes its names
// from (connectionVariable).
const (
	messageConnectionNotFound  = "this block names a connection the agent does not have"
	messageConnectionUnchecked = "the connection of this block could not be checked"
	// messageInvalidValuePrefix is followed by the variable's name.
	messageInvalidValuePrefix = "the connection this block names holds a value that cannot be used for "
	// messageReservedNamePrefix and messageReservedNameSuffix go around
	// the variable's name.
	messageReservedNamePrefix = "the pipeline lists "
	messageReservedNameSuffix = ", which is reserved for its connections, as an environment variable"
)

// The custom-code sentences. A path, the file's content and a parser's
// own message are never in one.
const (
	messageSourceNotFound       = "the custom code file this step names does not exist"
	messageSourceLink           = "the custom code file this step names is a symbolic link, which is never followed"
	messageSourceNotRegularFile = "the custom code file this step names is not a regular file"
	messageSourceTooLarge       = "the custom code file this step names is larger than 1 MiB"
	messageSourceNotText        = "the custom code file this step names is not UTF-8 text without a NUL"
	messageSourceReserved       = "the custom code file this step names is one of the pipeline's own files, pipeline.yaml or kpv-messages.json"
	messageSourceUnreadable     = "the custom code file this step names could not be read"
	messageSyntax               = "this step's custom code does not parse"
	messageSyntaxUnchecked      = "this step's custom code was not checked, because its syntax check could not run"
)
