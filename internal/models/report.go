package models

import "time"

// AssigneeStatusCount es el número de tickets de un agente (o sin agente) en un estado.
type AssigneeStatusCount struct {
	AssigneeID   *int64
	AssigneeName string
	Status       TicketStatus
	Count        int
}

// MonthlyAgentRow son los tickets de un agente en un mes, desglosados por estado.
type MonthlyAgentRow struct {
	// AgentID es nil en la fila de los tickets sin agente asignado.
	AgentID    *int64 `json:"agent_id"`
	AgentName  string `json:"agent_name"`
	Open       int    `json:"open"`
	InProgress int    `json:"in_progress"`
	OnHold     int    `json:"on_hold"`
	Resolved   int    `json:"resolved"`
	Closed     int    `json:"closed"`
	Total      int    `json:"total"`
}

// Add suma n tickets del estado indicado a la fila.
func (r *MonthlyAgentRow) Add(status TicketStatus, n int) {
	switch status {
	case StatusOpen:
		r.Open += n
	case StatusInProgress:
		r.InProgress += n
	case StatusOnHold:
		r.OnHold += n
	case StatusResolved:
		r.Resolved += n
	case StatusClosed:
		r.Closed += n
	}
	r.Total += n
}

// MonthlyReport es el resumen de los tickets creados en un mes, por agente.
type MonthlyReport struct {
	// Month tiene el formato AAAA-MM.
	Month string `json:"month"`
	// From y To delimitan el mes en UTC; ambos instantes están incluidos.
	From   time.Time         `json:"from"`
	To     time.Time         `json:"to"`
	Agents []MonthlyAgentRow `json:"agents"`
	Totals MonthlyAgentRow   `json:"totals"`
}
