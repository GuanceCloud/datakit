// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package httpapi

import (
	"errors"
	"net/http"

	uhttp "github.com/GuanceCloud/cliutils/network/http"
)

var OK = newErr(nil, http.StatusOK)

var (
	ErrBadReq = newErr(errors.New("bad request"), http.StatusBadRequest)

	ErrInvalidRequest  = newErr(errors.New("invalid request"), http.StatusBadRequest)
	ErrInvalidCategory = newErr(errors.New("invalid category"), http.StatusBadRequest)
	ErrInvalidPipeline = newErr(errors.New("invalid pipeline"), http.StatusBadRequest)
	ErrInvalidData     = newErr(errors.New("invalid data"), http.StatusBadRequest)
	ErrCompiledFailed  = newErr(errors.New("pipeline compile failed"), http.StatusBadRequest)
	ErrDecodeBody      = newErr(errors.New("decode body failed"), http.StatusBadRequest)

	ErrInvalidPrecision       = newErr(errors.New("invalid precision"), http.StatusBadRequest)
	ErrHTTPReadErr            = newErr(errors.New("HTTP read error"), http.StatusInternalServerError)
	ErrEmptyBody              = newErr(errors.New("empty body"), http.StatusBadRequest)
	ErrNoPoints               = newErr(errors.New("no points"), http.StatusBadRequest)
	ErrReloadDatakitFailed    = newErr(errors.New("reload datakit failed"), http.StatusInternalServerError)
	ErrUploadFileErr          = newErr(errors.New("upload file failed"), http.StatusInternalServerError)
	ErrInvalidToken           = newErr(errors.New("invalid token"), http.StatusForbidden)
	ErrUnknownRUMMeasurement  = newErr(errors.New("unknown RUM measurement"), http.StatusBadRequest)
	ErrRUMAppIDNotInWhiteList = newErr(errors.New("RUM app_id not in the white list"), http.StatusForbidden)
	ErrInvalidAPIHandler      = newErr(errors.New("invalid API handler"), http.StatusInternalServerError)

	ErrUpgradeFailed           = newErr(errors.New("upgrade failed"), http.StatusInternalServerError) // misc errors during upgrade
	ErrUpgradeGetVersionFailed = newErr(errors.New("datakit version failed"), http.StatusInternalServerError)
	ErrIsUpgrading             = newErr(errors.New("upgrade is on going"), http.StatusNotAcceptable)
	ErrDKVersionUptoDate       = newErr(errors.New("up to date"), http.StatusNotModified)

	ErrPublicAccessDisabled = newErr(errors.New("public access disabled"), http.StatusForbidden)
	ErrReachLimit           = newErr(errors.New("reach max API limit"), http.StatusTooManyRequests)
	ErrInputNotEnabled      = newErr(errors.New("input not enabled"), http.StatusServiceUnavailable)

	ErrInvalidJSON = newErr(errors.New("invalid JSON"), http.StatusBadRequest)

	// write body error.
	ErrInvalidJSONPoint     = newErr(errors.New("invalid json point"), http.StatusBadRequest)
	ErrInvalidLinePoint     = newErr(errors.New("invalid line point"), http.StatusBadRequest)
	ErrInvalidProtobufPoint = newErr(errors.New("invalid protobuf point"), http.StatusBadRequest)
	ErrStrictPoint          = newErr(errors.New("point got warning"), http.StatusBadRequest)
	ErrReadTimeout          = newErr(errors.New("read timeout"), http.StatusRequestTimeout)
	ErrWriteNotAccepted     = newErr(errors.New("write not accepted"), http.StatusServiceUnavailable)

	ErrDialtestingInvalidTask           = newErr(errors.New("InvalidTask"), http.StatusBadRequest)
	ErrDialtestingInternalNetworkDenied = newErr(errors.New("InternalNetworkDenied"), http.StatusBadRequest)
	ErrDialtestingQueueFull             = newErr(errors.New("ServerUnavailable"), http.StatusTooManyRequests)
	ErrDialtestingUnavailable           = newErr(errors.New("ServerUnavailable"), http.StatusServiceUnavailable)
	ErrDialtestingRunNotFound           = newErr(errors.New("RunNotFound"), http.StatusNotFound)
	ErrDialtestingExecutionFailed       = newErr(errors.New("ExecutionFailed"), http.StatusInternalServerError)

	ErrInvalidElectionStatus = newErr(errors.New("invalid election status"), http.StatusBadRequest)
)

func newErr(err error, code int) *uhttp.HttpError {
	return uhttp.NewNamespaceErr(err, code, "datakit")
}
