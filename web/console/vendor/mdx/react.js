// React, as the modules of an MDX page import it, by name or as its default. React is CommonJS, so each name it
// exports is named here; the bundles share one copy of it.
import React from "react";

export default React;
export const {
  Activity, Children, Component, Fragment, Profiler, PureComponent, StrictMode, Suspense, ViewTransition, act,
  addTransitionType, cache, cacheSignal, captureOwnerStack, cloneElement, createContext, createElement, createRef,
  forwardRef, isValidElement, lazy, memo, startTransition, use, useActionState, useCallback, useContext, useDebugValue,
  useDeferredValue, useEffect, useEffectEvent, useId, useImperativeHandle, useInsertionEffect, useLayoutEffect, useMemo,
  useOptimistic, useReducer, useRef, useState, useSyncExternalStore, useTransition, version,
} = React;
