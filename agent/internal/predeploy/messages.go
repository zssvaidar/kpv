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
	messageNoDeadLetterTopic = "this validate step routes invalid messages to a dead-letter topic but names none"
)
