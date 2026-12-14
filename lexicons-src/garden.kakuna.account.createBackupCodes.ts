import { lx } from 'prototypey';

import { changeErrors, changeFields } from './shared.ts';

export const gardenKakunaAccountCreateBackupCodes = lx.lexicon('garden.kakuna.account.createBackupCodes', {
	main: lx.procedure({
		description: "Replaces the account's backup codes. The old ones stop working. Needs an authenticator app or YubiKey.",
		input: { encoding: 'application/json', schema: lx.object(changeFields) },
		output: {
			encoding: 'application/json',
			schema: lx.object({ backupCodes: lx.array(lx.string({ maxLength: 16 }), { required: true }) }),
		},
		errors: changeErrors,
	}),
});
