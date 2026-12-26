package types

type CreateTaskRequest struct {
	Type       string                 `json:"type" binding:"required,oneof=checksum send_email generate_report resize_image custom"`
	Payload    map[string]interface{} `json:"payload" binding:"required"`
	Priority   int                    `json:"priority" binding:"min=0,max=10"`
	MaxRetries *int                   `json:"max_retries" binding:"omitempty,min=0,max=10"`
}
