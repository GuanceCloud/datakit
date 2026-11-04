import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";

export type IColumn = {
  key: string;
  title: string;
  isVisible: boolean;
}
interface ColumnState {
  tags: IColumn;
  collectors: IColumn;
  host_name: IColumn;
  ip: IColumn;
  os_arch: IColumn;
  status_text: IColumn;
  uptime: IColumn;
  environment: IColumn;
  last_update: IColumn;
  is_container_running: IColumn;
  datakit_version: IColumn;
  operation: IColumn;
}

const initialState: ColumnState = {
  tags: { key: "host_explorer.tags", title: "host_explorer.tags", isVisible: true },
  collectors: { key: "host_explorer.fields.collectors", title: "host_explorer.fields.collectors", isVisible: true },
  host_name: {
    key: "host_name",
    title: "host_name",
    isVisible: true,
  },
  ip: {
    key: "ip",
    title: "IP",
    isVisible: true,
  },
  os_arch: {
    key: "os_arch",
    title: "os_arch",
    isVisible: false,
  },
  status_text: {
    key: "status_text",
    title: "status_text",
    isVisible: true,
  },
  uptime: {
    key: "uptime",
    title: "uptime",
    isVisible: false,
  },
  environment: {
    key: "environment",
    title: "environment",
    isVisible: false,
  },
  last_update: {
    key: "last_update",
    title: "last_update",
    isVisible: false,
  },
  is_container_running: {
    key: "is_container_running",
    title: "is_container_running",
    isVisible: false,
  },
  datakit_version: {
    key: "datakit_version",
    title: "datakit_version",
    isVisible: true,
  },
  operation: {
    key: "operation",
    title: "operation",
    isVisible: true,
  },
}

const loadColumns = (storageColumnsKey: string): ColumnState => {
  const storageSchemaKey = storageColumnsKey + "_schema";
  const columnsString = localStorage.getItem(storageColumnsKey);
  if (columnsString) {
    try {
      const columns = { ...initialState, ...JSON.parse(columnsString) };
      // Older defaults hid the version column. Restore it once while retaining
      // all other choices, then respect subsequent visibility changes.
      if (localStorage.getItem(storageSchemaKey) !== '2') {
        columns.datakit_version = { ...initialState.datakit_version, isVisible: true };
        localStorage.setItem(storageColumnsKey, JSON.stringify(columns));
        localStorage.setItem(storageSchemaKey, '2');
      }
      return columns;
    } catch {
      localStorage.removeItem(storageColumnsKey)
    }
  }
  return initialState;
}

export const useAdditionalColumnOptions = (storageColumnsKey = "datakit_columns") => {
  const storageSchemaKey = storageColumnsKey + "_schema";
  const [newColumns, setNewColumns] = useState<ColumnState>(() => loadColumns(storageColumnsKey));
  const [translatedColumns, setTranslatedColumns] = useState<ColumnState>(newColumns);
  const handleColumnToggle = (key: string) => {
    const columns = { ...newColumns, [key]: { ...newColumns[key], isVisible: !newColumns[key].isVisible } };
    setNewColumns(columns);

    localStorage.setItem(storageColumnsKey, JSON.stringify(columns));
    localStorage.setItem(storageSchemaKey, '2');
  }
  const { t } = useTranslation();
  useEffect(() => {
    if (newColumns) {
      let columns = { ...newColumns };
      for (const key in columns) {
        columns[key] = {
          ...columns[key],
          title: t(columns[key].title),
        }
      }
      setTranslatedColumns({ ...columns });
    }
  }, [t, newColumns]);
  return {
    translatedColumns,
    handleColumnToggle,
  }
}

