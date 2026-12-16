package messages

import "strings"

const FolderCopied = "Copied folder path."

func FollowUps(n int) string {
	return counted(n, "1 follow-up queued", "{count} follow-ups queued")
}

func Requests(n int) string {
	return counted(n, "1 request", "{count} requests")
}

type Unconfirmed struct {
	Endpoint string
	Action   string
}

func (u Unconfirmed) CheckThread() string {
	const text = "{endpoint} lost the connection before confirming whether it could {action}. Check the thread before sending it again."
	return u.describe(text)
}

func (u Unconfirmed) CheckReceipt() string {
	const text = "{endpoint} lost the connection before confirming whether it could {action}. Check its receipt before sending again."
	return u.describe(text)
}

func (u Unconfirmed) describe(text string) string {
	if strings.TrimSpace(u.Endpoint) == "" {
		u.Endpoint = "The endpoint"
	}
	if strings.TrimSpace(u.Action) == "" {
		u.Action = "complete the operation"
	}
	return strings.NewReplacer("{endpoint}", u.Endpoint, "{action}", u.Action).Replace(text)
}

func InterruptFailed(cause string) string {
	if strings.TrimSpace(cause) == "" {
		return "Interrupt failed: no cause was reported."
	}
	return strings.Replace("Interrupt failed: {cause}", "{cause}", cause, 1)
}
