"use client";

import { createContext, useContext } from "react";
import type { User } from "./api";

export const UserContext = createContext<User | null>(null);

// Valido solo sotto (app)/layout, che monta le pagine dopo aver verificato la sessione.
export const useUser = () => useContext(UserContext) as User;
