package aserver

import (
	"database/sql"
	"errors"
	"log"
	"mime"
	"mosona-manager/internal/_type"
	"mosona-manager/internal/connect/conn"
	"mosona-manager/internal/db"
	"mosona-manager/internal/utils"
	"net/http"
	"strconv"
	"strings"

	"github.com/labstack/echo/v5"
)

func listServers(c *echo.Context) error {
	var cursor int64
	if raw := c.QueryParam("cursor"); raw != "" {
		var err error
		cursor, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || cursor <= 0 {
			return c.JSON(http.StatusBadRequest, _type.H{Code: "invalid", Msg: "Invalid cursor"})
		}
	}
	const pageSize = 50
	servers, err := db.ListServersPage(c.Request().Context(), c.Get("tid").(int64), cursor, pageSize+1)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, _type.H{Code: "error", Msg: "Failed to list servers"})
	}
	var nextCursor string
	if len(servers) > pageSize {
		servers = servers[:pageSize]
		nextCursor = strconv.FormatInt(servers[pageSize-1].ID, 10)
	}
	return c.JSON(http.StatusOK, _type.H{Code: "ok", Data: _type.Map{"servers": servers, "next_cursor": nextCursor}})
}

func addAutomation(c *echo.Context) error {
	req := c.Request()
	mediaType, _, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
	if err != nil || mediaType != echo.MIMEApplicationForm || req.URL.RawQuery != "" {
		return c.JSON(http.StatusBadRequest, _type.H{Code: "invalid", Msg: "Expected URL-encoded form data in the body"})
	}
	req.Body = http.MaxBytesReader(c.Response(), req.Body, 64<<10)
	if err := req.ParseForm(); err != nil {
		return c.JSON(http.StatusBadRequest, _type.H{Code: "invalid", Msg: "Invalid server form"})
	}
	mode := req.PostForm.Get("mode")
	if mode != "0" && mode != "1" && mode != "2" {
		return c.JSON(http.StatusBadRequest, _type.H{Code: "invalid", Msg: "Mode must be 0, 1, or 2"})
	}
	return addServer(c, true)
}

func patchMetadata(c *echo.Context) error {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		return c.JSON(http.StatusBadRequest, _type.H{Code: "invalid", Msg: "Invalid server ID"})
	}
	var patch db.ServerMetadataPatch
	if err := utils.DecodeAPIJSON(c.Response(), c.Request(), &patch); err != nil {
		return c.JSON(http.StatusBadRequest, _type.H{Code: "invalid", Msg: err.Error()})
	}
	if patch == (db.ServerMetadataPatch{}) {
		return c.JSON(http.StatusBadRequest, _type.H{Code: "invalid", Msg: "No changes were supplied"})
	}
	if patch.Name != nil {
		name := strings.TrimSpace(*patch.Name)
		if name == "" {
			return c.JSON(http.StatusBadRequest, _type.H{Code: "invalid", Msg: "Name is required"})
		}
		patch.Name = &name
	}
	if patch.Category != nil && *patch.Category <= 0 {
		return c.JSON(http.StatusBadRequest, _type.H{Code: "invalid_category", Msg: "Invalid category"})
	}
	reconcile, err := db.PatchServerMetadata(c.Request().Context(), c.Get("tid").(int64), id, patch)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return c.JSON(http.StatusNotFound, _type.H{Code: "not_found", Msg: "Server not found"})
	case errors.Is(err, db.ErrServerCategoryNotFound):
		return c.JSON(http.StatusBadRequest, _type.H{Code: "invalid_category", Msg: "Category does not belong to this team"})
	case err != nil:
		return c.JSON(http.StatusInternalServerError, _type.H{Code: "error", Msg: "Failed to update server"})
	}
	if reconcile {
		if err := conn.ReconcileServer(id); err != nil {
			log.Printf("Failed to reconcile server %d: %v", id, err)
		}
	}
	return c.JSON(http.StatusOK, _type.H{Code: "ok", Msg: "Server updated"})
}
