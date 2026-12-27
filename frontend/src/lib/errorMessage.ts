export function getNoteSaveError(error: unknown) {
  const message = getErrorMessage(error);
  if (message === "Network Error") return "请检查网络后重试。";
  if (error instanceof Error && "code" in error && error.code === "ECONNABORTED") {
    return "请求超时，请先核对保存结果。";
  }
  return message;
}

export function getErrorMessage(error: unknown) {
  if (error instanceof Error) {
    return error.message || "未知错误";
  }

  if (typeof error === "string") {
    return error || "未知错误";
  }

  if (
    error &&
    typeof error === "object" &&
    "message" in error &&
    typeof error.message === "string"
  ) {
    return error.message || "未知错误";
  }

  return "未知错误";
}
