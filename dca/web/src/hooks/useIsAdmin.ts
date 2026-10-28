import { useCallback, useEffect, useState } from "react";
import { useLazyGetAccountPermissionsQuery } from "src/store/consoleApi";
import { IAccountPermission } from "src/store/type";
import { SESSION_RESTORED } from 'src/api/session';

export function useIsAdmin(): boolean {
  const [isAdmin, setIsAdmin] = useState(false);
  const [getAccountPermissions, { data: accountPermissions }] = useLazyGetAccountPermissionsQuery()

  const isAdminByPermission = useCallback(
    (permission: IAccountPermission): boolean => {
      if (!permission) {
        return false
      }

      if (permission?.roles.length > 0 &&
        (permission.roles.includes("owner") || permission.roles.includes("wsAdmin"))) {
        return true
      }

      return false
    }
    , [])

  useEffect(() => {
    if (accountPermissions?.code === 200) {
      setIsAdmin(isAdminByPermission(accountPermissions?.content))
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [accountPermissions])


  useEffect(() => {
    getAccountPermissions()
    const restored = () => { getAccountPermissions() }
    window.addEventListener(SESSION_RESTORED, restored)
    return () => window.removeEventListener(SESSION_RESTORED, restored)

    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  return isAdmin
}

// Match the server's mutation permission instead of inferring it from role names.
export function useCanManageDatakit(): boolean {
  const [getPermissions, { data }] = useLazyGetAccountPermissionsQuery()
  useEffect(() => {
    getPermissions()
    const restored = () => { getPermissions() }
    window.addEventListener(SESSION_RESTORED, restored)
    return () => window.removeEventListener(SESSION_RESTORED, restored)
  }, [getPermissions])
  return data?.code === 200 && !!data.content?.permissions?.includes('dca.*')
}
